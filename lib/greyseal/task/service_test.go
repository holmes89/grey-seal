package task_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/holmes89/grey-seal/lib/greyseal/task"
	"github.com/holmes89/grey-seal/lib/greyseal/task/mocks"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/suite"
	"go.uber.org/zap"
)

const testSchema = `{"type":"object","additionalProperties":false,"required":["answer"],"properties":{"answer":{"type":"string","maxLength":10}}}`

type TaskServiceTestSuite struct {
	suite.Suite
	completer *mocks.MockCompleter
	svc       task.Service
	events    []task.Event
}

func TestTaskServiceTestSuite(t *testing.T) {
	suite.Run(t, new(TaskServiceTestSuite))
}

func (s *TaskServiceTestSuite) SetupTest() {
	dir := s.T().TempDir()
	write := func(name, body string) {
		s.Require().NoError(os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644))
	}
	write("answer.yaml", "slug: test.answer\nmodel_alias: test-small\nsystem: Answer briefly.\nmax_tokens: 50\ncallers: [tester]\noutput_schema: '"+testSchema+"'\n")
	write("noschema.yaml", "slug: test.noschema\nmodel_alias: test-small\nsystem: Do it.\nmax_attempts: 1\n")
	roles, err := task.LoadRoles(dir)
	s.Require().NoError(err)

	s.completer = mocks.NewMockCompleter(s.T())
	s.svc = task.NewTaskService(roles, s.completer, zap.NewNop())
	s.events = nil
}

func (s *TaskServiceTestSuite) run(req task.Request) error {
	return s.svc.RunTask(context.Background(), req, func(e task.Event) error {
		s.events = append(s.events, e)
		return nil
	})
}

func (s *TaskServiceTestSuite) TestHappyPath() {
	var got task.Completion
	s.completer.On("Complete", mock.Anything, mock.Anything).
		Run(func(args mock.Arguments) { got = args.Get(1).(task.Completion) }).
		Return(&task.CompletionResult{Content: "{ \"answer\": \"yes\" }", PromptTokens: 40, CompletionTokens: 5}, nil).Once()

	err := s.run(task.Request{
		Role: "test.answer", Caller: "tester", Input: "Is it?",
		Context:        []task.ContextDoc{{Label: "Glossary", Text: "it: the thing"}, {Text: "   "}},
		IdempotencyKey: "unit:1",
	})
	s.Require().NoError(err)

	s.Equal("test-small", got.Model)
	s.Equal("test_answer", got.SchemaName)
	s.JSONEq(testSchema, string(got.Schema))
	s.Equal(50, got.MaxTokens)
	s.Require().Len(got.Messages, 2)
	s.Equal("system", got.Messages[0].Role)
	s.True(strings.HasPrefix(got.Messages[0].Content, "Answer briefly."))
	s.Contains(got.Messages[0].Content, testSchema, "the schema is in the prompt too, for models without grammar constraints")
	s.Equal("user", got.Messages[1].Role)
	s.Equal("Is it?\n\n## Glossary\n\nit: the thing", got.Messages[1].Content)
	s.Equal(map[string]string{"task_role": "test.answer", "task_caller": "tester", "idempotency_key": "unit:1"}, got.Metadata)

	s.Require().Len(s.events, 3)
	s.Require().NotNil(s.events[0].Progress)
	s.Equal("calling_model", s.events[0].Progress.Stage)
	s.Equal(1, s.events[0].Progress.Attempt)
	s.Equal(`{"answer":"yes"}`, s.events[1].ResultJSON)
	s.Require().NotNil(s.events[2].Complete)
	s.Equal("test.answer", s.events[2].Complete.Role)
	s.Equal("test-small", s.events[2].Complete.Model)
	s.Equal(40, s.events[2].Complete.PromptTokens)
	s.Equal(5, s.events[2].Complete.CompletionTokens)
	s.Equal(1, s.events[2].Complete.Attempts)
}

func (s *TaskServiceTestSuite) TestFencedReplyIsAccepted() {
	s.completer.On("Complete", mock.Anything, mock.Anything).
		Return(&task.CompletionResult{Content: "```json\n{\"answer\":\"ok\"}\n```"}, nil).Once()
	s.Require().NoError(s.run(task.Request{Role: "test.answer", Caller: "tester", Input: "x"}))
	s.Equal(`{"answer":"ok"}`, s.events[1].ResultJSON)
}

func (s *TaskServiceTestSuite) TestRequestSchemaOverridesRoleDefault() {
	schema := `{"type":"object","required":["n"],"properties":{"n":{"type":"integer"}}}`
	s.completer.On("Complete", mock.Anything, mock.MatchedBy(func(c task.Completion) bool {
		return string(c.Schema) == schema
	})).Return(&task.CompletionResult{Content: `{"n": 3}`}, nil).Once()
	s.Require().NoError(s.run(task.Request{Role: "test.answer", Caller: "tester", Input: "x", OutputSchema: schema}))
	s.Equal(`{"n":3}`, s.events[1].ResultJSON)
}

func (s *TaskServiceTestSuite) TestInvalidReplyIsRetriedWithFeedbackThenSucceeds() {
	s.completer.On("Complete", mock.Anything, mock.MatchedBy(func(c task.Completion) bool { return len(c.Messages) == 2 })).
		Return(&task.CompletionResult{Content: `{"answer":"far too long an answer"}`, PromptTokens: 10, CompletionTokens: 8}, nil).Once()
	s.completer.On("Complete", mock.Anything, mock.MatchedBy(func(c task.Completion) bool {
		return len(c.Messages) == 4 && c.Messages[2].Role == "assistant" &&
			strings.Contains(c.Messages[3].Content, "does not match the required JSON Schema")
	})).Return(&task.CompletionResult{Content: `{"answer":"short"}`, PromptTokens: 30, CompletionTokens: 4}, nil).Once()

	s.Require().NoError(s.run(task.Request{Role: "test.answer", Caller: "tester", Input: "x"}))
	stages := []string{}
	for _, e := range s.events {
		if e.Progress != nil {
			stages = append(stages, e.Progress.Stage)
		}
	}
	s.Equal([]string{"calling_model", "invalid_reply", "calling_model"}, stages)
	last := s.events[len(s.events)-1].Complete
	s.Require().NotNil(last)
	s.Equal(2, last.Attempts)
	s.Equal(40, last.PromptTokens)
	s.Equal(12, last.CompletionTokens)
}

func (s *TaskServiceTestSuite) TestInvalidReplyEveryAttemptIsAnError() {
	s.completer.On("Complete", mock.Anything, mock.Anything).
		Return(&task.CompletionResult{Content: `not json`}, nil).Twice()
	err := s.run(task.Request{Role: "test.answer", Caller: "tester", Input: "x"})
	s.ErrorIs(err, task.ErrInvalidReply)
	for _, e := range s.events {
		s.Empty(e.ResultJSON, "no result is emitted for an invalid reply")
		s.Nil(e.Complete)
	}
}

func (s *TaskServiceTestSuite) TestModelFailureIsReturnedNotRetried() {
	s.completer.On("Complete", mock.Anything, mock.Anything).
		Return(nil, errors.New("HTTP 500: ollama down")).Once()
	err := s.run(task.Request{Role: "test.answer", Caller: "tester", Input: "x"})
	s.ErrorIs(err, task.ErrModel)
	s.ErrorContains(err, "ollama down")
}

func (s *TaskServiceTestSuite) TestRequestErrors() {
	cases := []struct {
		name string
		req  task.Request
		want error
	}{
		{"unknown role", task.Request{Role: "nope", Input: "x"}, task.ErrUnknownRole},
		{"caller not allowed", task.Request{Role: "test.answer", Caller: "fox", Input: "x"}, task.ErrCallerNotAllowed},
		{"images", task.Request{Role: "test.answer", Caller: "tester", Input: "x", Images: [][]byte{{1}}}, task.ErrUnsupported},
		{"empty input", task.Request{Role: "test.answer", Caller: "tester", Input: "  "}, task.ErrInvalidRequest},
		{"no schema anywhere", task.Request{Role: "test.noschema", Input: "x"}, task.ErrInvalidRequest},
		{"bad schema", task.Request{Role: "test.noschema", Input: "x", OutputSchema: `{"type": 7}`}, task.ErrInvalidRequest},
		{"schema not json", task.Request{Role: "test.noschema", Input: "x", OutputSchema: `{`}, task.ErrInvalidRequest},
		{"remote ref", task.Request{Role: "test.noschema", Input: "x", OutputSchema: `{"$ref":"https://example.com/s.json"}`}, task.ErrInvalidRequest},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			s.events = nil
			err := s.run(tc.req)
			s.ErrorIs(err, tc.want)
			s.Empty(s.events)
		})
	}
	s.completer.AssertNotCalled(s.T(), "Complete", mock.Anything, mock.Anything)
}

func (s *TaskServiceTestSuite) TestEmitErrorAborts() {
	wantErr := errors.New("client gone")
	err := s.svc.RunTask(context.Background(), task.Request{Role: "test.answer", Caller: "tester", Input: "x"},
		func(task.Event) error { return wantErr })
	s.ErrorIs(err, wantErr)
	s.completer.AssertNotCalled(s.T(), "Complete", mock.Anything, mock.Anything)
}

func TestEmbeddedRoleSchemas(t *testing.T) {
	roles, err := task.LoadRoles("")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		role, reply string
		ok          bool
	}{
		{"andre.briefing.compose", `{"greeting":"Morning. Two new pieces on the agent-runner thread.","items":[{"id":"c1","why":"It measures the exact failure mode you hit last week."}]}`, true},
		{"andre.briefing.compose", `{"greeting":"Hi","items":[]}`, true},
		{"andre.briefing.compose", `{"greeting":"Hi","items":[{"id":"c1","why":"` + strings.Repeat("x", 201) + `"}]}`, false},
		{"andre.briefing.compose", `{"greeting":"` + strings.Repeat("x", 241) + `","items":[]}`, false},
		{"andre.briefing.compose", `{"greeting":"Hi","items":[{"id":"c1"}]}`, false},
		{"andre.briefing.compose", `{"greeting":"Hi","items":[],"extra":1}`, false},
		{"sealion.candidate.summary", `{"summary":"Two sentences about the article.","keywords":["go","testing"]}`, true},
		{"sealion.candidate.summary", `{"summary":"` + strings.Repeat("x", 301) + `","keywords":["go"]}`, false},
		{"sealion.candidate.summary", `{"summary":"ok","keywords":["a","b","c","d","e","f"]}`, false},
		{"sealion.candidate.summary", `{"summary":"ok","keywords":[]}`, false},
		{"loggerhead.week.narrative", `{"narrative":"A week spent on systems: I finished Thinking in Systems and shipped the week view."}`, true},
		{"loggerhead.week.narrative", `{"narrative":""}`, false},
		{"loggerhead.week.narrative", `{"narrative":"` + strings.Repeat("x", 801) + `"}`, false},
		{"loggerhead.week.narrative", `{"narrative":"ok","title":"extra"}`, false},
		{"loggerhead.week.narrative", `{}`, false},
	}
	for i, tc := range cases {
		completer := mocks.NewMockCompleter(t)
		// An invalid reply is retried once (max_attempts 2).
		calls := 1
		if !tc.ok {
			calls = 2
		}
		completer.On("Complete", mock.Anything, mock.Anything).Return(&task.CompletionResult{Content: tc.reply}, nil).Times(calls)
		svc := task.NewTaskService(roles, completer, zap.NewNop())
		caller := "sealion"
		if strings.HasPrefix(tc.role, "loggerhead.") {
			caller = "loggerhead"
		}
		err := svc.RunTask(context.Background(), task.Request{Role: tc.role, Caller: caller, Input: "packet"}, func(task.Event) error { return nil })
		if tc.ok && err != nil {
			t.Errorf("case %d (%s): want valid, got %v", i, tc.role, err)
		}
		if !tc.ok && !errors.Is(err, task.ErrInvalidReply) {
			t.Errorf("case %d (%s): want ErrInvalidReply, got %v", i, tc.role, err)
		}
	}
}
