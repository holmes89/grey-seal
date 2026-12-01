package litellm_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/holmes89/grey-seal/lib/greyseal/task"
	"github.com/holmes89/grey-seal/lib/repo/litellm"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func completion() task.Completion {
	temp := 0.2
	return task.Completion{
		Model:       "andre-small",
		Messages:    []task.Message{{Role: "system", Content: "sys"}, {Role: "user", Content: "in"}},
		SchemaName:  "andre_briefing_compose",
		Schema:      []byte(`{"type":"object"}`),
		MaxTokens:   100,
		Temperature: &temp,
		Metadata:    map[string]string{"task_role": "andre.briefing.compose"},
	}
}

func TestComplete_SendsStructuredOutputRequest(t *testing.T) {
	var gotPath, gotAuth string
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth = r.URL.Path, r.Header.Get("Authorization")
		raw, _ := io.ReadAll(r.Body)
		require.NoError(t, json.Unmarshal(raw, &got))
		_, _ = w.Write([]byte(`{"model":"ollama_chat/llama3.2:1b","choices":[{"message":{"content":"{\"a\":1}"},"finish_reason":"stop"}],"usage":{"prompt_tokens":12,"completion_tokens":3}}`))
	}))
	defer srv.Close()

	res, err := litellm.NewClient(srv.URL+"/", "sk-test", srv.Client()).Complete(context.Background(), completion())
	require.NoError(t, err)

	assert.Equal(t, "/v1/chat/completions", gotPath)
	assert.Equal(t, "Bearer sk-test", gotAuth)
	assert.Equal(t, "andre-small", got["model"])
	assert.Equal(t, false, got["stream"])
	assert.EqualValues(t, 100, got["max_tokens"])
	assert.EqualValues(t, 0.2, got["temperature"])
	rf := got["response_format"].(map[string]any)
	assert.Equal(t, "json_schema", rf["type"])
	js := rf["json_schema"].(map[string]any)
	assert.Equal(t, "andre_briefing_compose", js["name"])
	assert.Equal(t, map[string]any{"type": "object"}, js["schema"])
	msgs := got["messages"].([]any)
	require.Len(t, msgs, 2)
	assert.Equal(t, map[string]any{"role": "system", "content": "sys"}, msgs[0])
	assert.Equal(t, map[string]any{"task_role": "andre.briefing.compose"}, got["metadata"])

	assert.Equal(t, `{"a":1}`, res.Content)
	assert.Equal(t, "ollama_chat/llama3.2:1b", res.Model)
	assert.Equal(t, 12, res.PromptTokens)
	assert.Equal(t, 3, res.CompletionTokens)
}

func TestComplete_BaseURLWithV1AndNoKey(t *testing.T) {
	var gotPath, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth = r.URL.Path, r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{}"}}]}`))
	}))
	defer srv.Close()

	_, err := litellm.NewClient(srv.URL+"/v1", "", srv.Client()).Complete(context.Background(), completion())
	require.NoError(t, err)
	assert.Equal(t, "/v1/chat/completions", gotPath)
	assert.Empty(t, gotAuth)
}

func TestComplete_Errors(t *testing.T) {
	cases := map[string]struct {
		status  int
		body    string
		wantErr string
	}{
		"gateway error json": {http.StatusBadRequest, `{"error":{"message":"Invalid model name passed in model=nope"}}`, "HTTP 400: Invalid model name passed in model=nope"},
		"gateway error text": {http.StatusBadGateway, `upstream down`, "HTTP 502: upstream down"},
		"no choices":         {http.StatusOK, `{"choices":[]}`, "no choices"},
		"empty reply":        {http.StatusOK, `{"choices":[{"message":{"content":"  "},"finish_reason":"length"}]}`, `empty reply (finish_reason "length")`},
		"not json":           {http.StatusOK, `<html>`, "decode response"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			_, err := litellm.NewClient(srv.URL, "k", srv.Client()).Complete(context.Background(), completion())
			assert.ErrorContains(t, err, tc.wantErr)
		})
	}

	t.Run("unreachable", func(t *testing.T) {
		srv := httptest.NewServer(http.NotFoundHandler())
		url := srv.URL
		srv.Close()
		_, err := litellm.NewClient(url, "", nil).Complete(context.Background(), completion())
		assert.Error(t, err)
	})

	t.Run("invalid schema is refused before sending", func(t *testing.T) {
		c := completion()
		c.Schema = []byte(`{`)
		_, err := litellm.NewClient("http://127.0.0.1:1", "", nil).Complete(context.Background(), c)
		assert.ErrorContains(t, err, "valid JSON schema")
	})
}
