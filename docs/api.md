# Protocol Documentation
<a name="top"></a>

## Table of Contents

- [schemas/greyseal/v1/agent.proto](#schemas_greyseal_v1_agent-proto)
    - [AgentRun](#schemas-greyseal-v1-AgentRun)
  
- [schemas/greyseal/v1/conversation.proto](#schemas_greyseal_v1_conversation-proto)
    - [Conversation](#schemas-greyseal-v1-Conversation)
    - [Message](#schemas-greyseal-v1-Message)
  
    - [MessageRole](#schemas-greyseal-v1-MessageRole)
  
- [schemas/greyseal/v1/resource.proto](#schemas_greyseal_v1_resource-proto)
    - [Resource](#schemas-greyseal-v1-Resource)
  
    - [Source](#schemas-greyseal-v1-Source)
  
- [schemas/greyseal/v1/services/agent.proto](#schemas_greyseal_v1_services_agent-proto)
    - [AgentRunEvent](#schemas-greyseal-services-v1-AgentRunEvent)
    - [CancelAgentRunRequest](#schemas-greyseal-services-v1-CancelAgentRunRequest)
    - [CancelAgentRunResponse](#schemas-greyseal-services-v1-CancelAgentRunResponse)
    - [GetAgentRunHandoffRequest](#schemas-greyseal-services-v1-GetAgentRunHandoffRequest)
    - [GetAgentRunHandoffResponse](#schemas-greyseal-services-v1-GetAgentRunHandoffResponse)
    - [GetAgentRunRequest](#schemas-greyseal-services-v1-GetAgentRunRequest)
    - [GetAgentRunResponse](#schemas-greyseal-services-v1-GetAgentRunResponse)
    - [ListAgentRunsRequest](#schemas-greyseal-services-v1-ListAgentRunsRequest)
    - [ListAgentRunsResponse](#schemas-greyseal-services-v1-ListAgentRunsResponse)
    - [RunAgentTaskRequest](#schemas-greyseal-services-v1-RunAgentTaskRequest)
    - [RunAgentTaskResponse](#schemas-greyseal-services-v1-RunAgentTaskResponse)
    - [SteerAgentRunRequest](#schemas-greyseal-services-v1-SteerAgentRunRequest)
    - [SteerAgentRunResponse](#schemas-greyseal-services-v1-SteerAgentRunResponse)
    - [StreamAgentRunRequest](#schemas-greyseal-services-v1-StreamAgentRunRequest)
  
    - [AgentService](#schemas-greyseal-services-v1-AgentService)
  
- [schemas/greyseal/v1/services/conversation.proto](#schemas_greyseal_v1_services_conversation-proto)
    - [ChatRequest](#schemas-greyseal-services-v1-ChatRequest)
    - [ChatResponse](#schemas-greyseal-services-v1-ChatResponse)
    - [CreateConversationRequest](#schemas-greyseal-services-v1-CreateConversationRequest)
    - [CreateConversationResponse](#schemas-greyseal-services-v1-CreateConversationResponse)
    - [DeleteConversationRequest](#schemas-greyseal-services-v1-DeleteConversationRequest)
    - [DeleteConversationResponse](#schemas-greyseal-services-v1-DeleteConversationResponse)
    - [GetConversationRequest](#schemas-greyseal-services-v1-GetConversationRequest)
    - [GetConversationResponse](#schemas-greyseal-services-v1-GetConversationResponse)
    - [KeepDraftRequest](#schemas-greyseal-services-v1-KeepDraftRequest)
    - [KeepDraftResponse](#schemas-greyseal-services-v1-KeepDraftResponse)
    - [ListConversationsRequest](#schemas-greyseal-services-v1-ListConversationsRequest)
    - [ListConversationsResponse](#schemas-greyseal-services-v1-ListConversationsResponse)
    - [SubmitFeedbackRequest](#schemas-greyseal-services-v1-SubmitFeedbackRequest)
    - [SubmitFeedbackResponse](#schemas-greyseal-services-v1-SubmitFeedbackResponse)
    - [UpdateConversationRequest](#schemas-greyseal-services-v1-UpdateConversationRequest)
    - [UpdateConversationResponse](#schemas-greyseal-services-v1-UpdateConversationResponse)
  
    - [ConversationService](#schemas-greyseal-services-v1-ConversationService)
  
- [schemas/greyseal/v1/services/draft.proto](#schemas_greyseal_v1_services_draft-proto)
    - [DraftDocumentChunk](#schemas-greyseal-services-v1-DraftDocumentChunk)
    - [DraftDocumentRequest](#schemas-greyseal-services-v1-DraftDocumentRequest)
    - [ProposedSpec](#schemas-greyseal-services-v1-ProposedSpec)
    - [ProposedTicket](#schemas-greyseal-services-v1-ProposedTicket)
  
    - [DraftKind](#schemas-greyseal-services-v1-DraftKind)
  
    - [DraftService](#schemas-greyseal-services-v1-DraftService)
  
- [schemas/greyseal/v1/services/resource.proto](#schemas_greyseal_v1_services_resource-proto)
    - [DeleteResourceRequest](#schemas-greyseal-services-v1-DeleteResourceRequest)
    - [DeleteResourceResponse](#schemas-greyseal-services-v1-DeleteResourceResponse)
    - [GetResourceRequest](#schemas-greyseal-services-v1-GetResourceRequest)
    - [GetResourceResponse](#schemas-greyseal-services-v1-GetResourceResponse)
    - [IngestResourceRequest](#schemas-greyseal-services-v1-IngestResourceRequest)
    - [IngestResourceResponse](#schemas-greyseal-services-v1-IngestResourceResponse)
    - [ListResourcesRequest](#schemas-greyseal-services-v1-ListResourcesRequest)
    - [ListResourcesResponse](#schemas-greyseal-services-v1-ListResourcesResponse)
  
    - [ResourceService](#schemas-greyseal-services-v1-ResourceService)
  
- [schemas/greyseal/v1/services/task.proto](#schemas_greyseal_v1_services_task-proto)
    - [RunTaskEvent](#schemas-greyseal-services-v1-RunTaskEvent)
    - [RunTaskRequest](#schemas-greyseal-services-v1-RunTaskRequest)
    - [TaskComplete](#schemas-greyseal-services-v1-TaskComplete)
    - [TaskContextDoc](#schemas-greyseal-services-v1-TaskContextDoc)
    - [TaskProgress](#schemas-greyseal-services-v1-TaskProgress)
  
    - [TaskService](#schemas-greyseal-services-v1-TaskService)
  
- [schemas/greyseal/v1/worktype.proto](#schemas_greyseal_v1_worktype-proto)
    - [WorkType](#schemas-greyseal-v1-WorkType)
  
- [schemas/greyseal/v1/services/worktype.proto](#schemas_greyseal_v1_services_worktype-proto)
    - [ListWorkTypesRequest](#schemas-greyseal-services-v1-ListWorkTypesRequest)
    - [ListWorkTypesResponse](#schemas-greyseal-services-v1-ListWorkTypesResponse)
  
    - [WorkTypeService](#schemas-greyseal-services-v1-WorkTypeService)
  
- [Scalar Value Types](#scalar-value-types)



<a name="schemas_greyseal_v1_agent-proto"></a>
<p align="right"><a href="#top">Top</a></p>

## schemas/greyseal/v1/agent.proto



<a name="schemas-greyseal-v1-AgentRun"></a>

### AgentRun
AgentRun is the persisted state of one agentic coding-task run.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| uuid | [string](#string) |  |  |
| provider | [string](#string) |  | provider: &#34;aider&#34; (code-editing runs in disposable containers), &#34;ollama:&lt;model&gt;&#34; (in-process tool-calling runs, e.g. design → draft tickets, with tools supplied over MCP) or &#34;acp:&lt;agent&gt;&#34; (an ACP agent such as &#34;acp:opencode&#34; in the run&#39;s sandbox). |
| repo_url | [string](#string) |  | repo_url is set for &#34;aider&#34; runs; empty for &#34;ollama:&lt;model&gt;&#34; runs, which have no repository. |
| status | [string](#string) |  | status: &#34;running&#34; | &#34;idle&#34; | &#34;terminated&#34; | &#34;error&#34;. |
| session_id | [string](#string) |  | session_id is the provider&#39;s session identifier — for Claude this is a Managed Agents session ID, usable to build a Console trace-view link. |
| pr_url | [string](#string) |  | pr_url is populated once the agent opens a pull request, if it does. |
| error | [string](#string) |  | error holds a human-readable failure reason when status is &#34;error&#34;. |
| created_at | [google.protobuf.Timestamp](#google-protobuf-Timestamp) |  |  |
| updated_at | [google.protobuf.Timestamp](#google-protobuf-Timestamp) |  |  |
| ticket_uuid | [string](#string) |  | ticket_uuid is the Rabbit ticket the run works on, when it has one. |
| isolation | [string](#string) |  | isolation is where the run executes: &#34;container&#34; (the run&#39;s sandbox) or &#34;host&#34; (only when explicitly requested). Empty for in-process &#34;ollama:&lt;model&gt;&#34; runs, which have no workspace. |
| stop_reason | [string](#string) |  | stop_reason says why an &#34;acp:&lt;agent&gt;&#34; run ended: &#34;finished&#34;, &#34;cancelled&#34;, &#34;loop_guard&#34;, &#34;policy&#34;, &#34;timeout&#34; or &#34;error&#34;. Empty while the run is going, and for providers that don&#39;t report one. |
| stop_detail | [string](#string) |  | stop_detail explains stop_reason in a line: the cancel reason, the call the loop guard stopped, the policy refusal or the error. |
| handoff | [string](#string) |  | handoff is the run&#39;s redacted evidence handoff (markdown), once written. |
| handoff_status | [string](#string) |  | handoff_status tracks the handoff: empty until the run has one, then the state the handoff publisher records. |
| role | [string](#string) |  | role is the agent role the run played, e.g. &#34;builder&#34; or &#34;inspector&#34;. |
| model | [string](#string) |  | model is the model the run used, e.g. &#34;opencode-go/qwen3.8-max&#34;, and model_family its family under the role&#39;s model profile (&#34;qwen&#34;). |
| model_family | [string](#string) |  |  |





 

 

 

 



<a name="schemas_greyseal_v1_conversation-proto"></a>
<p align="right"><a href="#top">Top</a></p>

## schemas/greyseal/v1/conversation.proto



<a name="schemas-greyseal-v1-Conversation"></a>

### Conversation
Conversation is a chat session that persists and can be resumed.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| uuid | [string](#string) |  |  |
| title | [string](#string) |  | title is an optional display name; can be set manually or auto-generated from the first exchange. |
| resource_uuids | [string](#string) | repeated | resource_uuids optionally scopes retrieval to a specific set of resources. When empty, all indexed resources are searched. |
| summary | [string](#string) |  | summary holds a rolling compressed summary of older messages to manage context window length. |
| messages | [Message](#schemas-greyseal-v1-Message) | repeated |  |
| created_at | [google.protobuf.Timestamp](#google-protobuf-Timestamp) |  |  |
| updated_at | [google.protobuf.Timestamp](#google-protobuf-Timestamp) |  |  |
| work_type | [string](#string) |  | work_type is the id of the work type (design, discovery, ...) chosen for this conversation. &#34;pending&#34; until the user answers the welcome message; empty on conversations created before work types existed (plain chat). |
| pending_chain_offer | [string](#string) |  | pending_chain_offer is the work type id offered as a next step after keeping a draft (e.g. &#34;design&#34; after a discovery doc is kept), empty once answered or when no chain was offered. |
| pending_chain_offer_source | [string](#string) |  | pending_chain_offer_source is the kept draft&#39;s own content, used as the seed when the offer is accepted instead of re-deriving it from the chat transcript. Empty alongside pending_chain_offer. |






<a name="schemas-greyseal-v1-Message"></a>

### Message
Message is a single turn in a conversation.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| uuid | [string](#string) |  |  |
| conversation_uuid | [string](#string) |  |  |
| role | [MessageRole](#schemas-greyseal-v1-MessageRole) |  |  |
| content | [string](#string) |  |  |
| resource_uuids | [string](#string) | repeated | resource_uuids holds references to indexed resources used to generate this response (populated for ASSISTANT messages). |
| feedback | [int32](#int32) |  | feedback allows simple quality tracking: -1 negative, 0 neutral, 1 positive. |
| created_at | [google.protobuf.Timestamp](#google-protobuf-Timestamp) |  |  |
| draft_kind | [string](#string) |  | draft_kind is set (discovery, design, tickets) on assistant messages that are drafts the user can keep or retry; empty for ordinary messages. |
| kept_ref | [string](#string) |  | kept_ref records where a kept draft was written, e.g. &#34;design:&lt;uuid&gt;&#34;; empty until the draft is kept. |





 


<a name="schemas-greyseal-v1-MessageRole"></a>

### MessageRole


| Name | Number | Description |
| ---- | ------ | ----------- |
| MESSAGE_ROLE_UNSPECIFIED | 0 |  |
| MESSAGE_ROLE_USER | 1 |  |
| MESSAGE_ROLE_ASSISTANT | 2 |  |


 

 

 



<a name="schemas_greyseal_v1_resource-proto"></a>
<p align="right"><a href="#top">Top</a></p>

## schemas/greyseal/v1/resource.proto



<a name="schemas-greyseal-v1-Resource"></a>

### Resource
Resource represents an ingested and indexed document used as conversation context.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| uuid | [string](#string) |  |  |
| name | [string](#string) |  |  |
| service | [string](#string) |  |  |
| entity | [string](#string) |  |  |
| source | [Source](#schemas-greyseal-v1-Source) |  |  |
| path | [string](#string) |  |  |
| created_at | [google.protobuf.Timestamp](#google-protobuf-Timestamp) |  |  |
| indexed_at | [google.protobuf.Timestamp](#google-protobuf-Timestamp) |  |  |





 


<a name="schemas-greyseal-v1-Source"></a>

### Source


| Name | Number | Description |
| ---- | ------ | ----------- |
| SOURCE_UNSPECIFIED | 0 |  |
| SOURCE_WEBSITE | 1 |  |
| SOURCE_PDF | 2 |  |
| SOURCE_TEXT | 3 |  |


 

 

 



<a name="schemas_greyseal_v1_services_agent-proto"></a>
<p align="right"><a href="#top">Top</a></p>

## schemas/greyseal/v1/services/agent.proto



<a name="schemas-greyseal-services-v1-AgentRunEvent"></a>

### AgentRunEvent
AgentRunEvent is one relayed event from a running agent session.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| type | [string](#string) |  | type: the provider event type, e.g. &#34;agent.message&#34;, &#34;agent.tool_use&#34;, &#34;agent.plan&#34;, &#34;agent.policy&#34;, &#34;agent.guard&#34;, &#34;session.steered&#34;, &#34;session.status_idle&#34;, &#34;session.status_terminated&#34;. |
| message | [string](#string) |  | message is human-readable text for message/tool-use events. |
| status | [string](#string) |  | status is populated on status-change events: &#34;running&#34; | &#34;idle&#34; | &#34;terminated&#34; | &#34;error&#34;. |






<a name="schemas-greyseal-services-v1-CancelAgentRunRequest"></a>

### CancelAgentRunRequest



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| run_uuid | [string](#string) |  |  |
| reason | [string](#string) |  | reason is recorded on the run as its stop_detail. |






<a name="schemas-greyseal-services-v1-CancelAgentRunResponse"></a>

### CancelAgentRunResponse



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| data | [schemas.greyseal.v1.AgentRun](#schemas-greyseal-v1-AgentRun) |  |  |






<a name="schemas-greyseal-services-v1-GetAgentRunHandoffRequest"></a>

### GetAgentRunHandoffRequest



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| run_uuid | [string](#string) |  |  |






<a name="schemas-greyseal-services-v1-GetAgentRunHandoffResponse"></a>

### GetAgentRunHandoffResponse



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| run_uuid | [string](#string) |  |  |
| handoff | [string](#string) |  |  |
| handoff_status | [string](#string) |  |  |






<a name="schemas-greyseal-services-v1-GetAgentRunRequest"></a>

### GetAgentRunRequest



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| uuid | [string](#string) |  |  |






<a name="schemas-greyseal-services-v1-GetAgentRunResponse"></a>

### GetAgentRunResponse



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| data | [schemas.greyseal.v1.AgentRun](#schemas-greyseal-v1-AgentRun) |  |  |






<a name="schemas-greyseal-services-v1-ListAgentRunsRequest"></a>

### ListAgentRunsRequest



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| status | [string](#string) | optional | status filters to exactly this value (e.g. &#34;running&#34;, &#34;idle&#34;, &#34;terminated&#34;) when set; unset/empty returns every run. |
| count | [int32](#int32) | optional | count caps the number of runs returned (newest-first); 0/unset means no cap. |






<a name="schemas-greyseal-services-v1-ListAgentRunsResponse"></a>

### ListAgentRunsResponse



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| data | [schemas.greyseal.v1.AgentRun](#schemas-greyseal-v1-AgentRun) | repeated |  |
| count | [int32](#int32) |  |  |






<a name="schemas-greyseal-services-v1-RunAgentTaskRequest"></a>

### RunAgentTaskRequest



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| provider | [string](#string) |  | provider: &#34;aider&#34; (code-editing run) or &#34;ollama:&lt;model&gt;&#34; (in-process tool-calling run — task_description carries the input, e.g. a design to decompose into draft tickets; repo_url/github_token/branch are unused). |
| repo_url | [string](#string) |  |  |
| github_token | [string](#string) |  | github_token authorizes cloning and opening a PR against repo_url. Never persisted — used only to start the provider session. Unused for &#34;ollama:&#34;. |
| branch | [string](#string) |  | branch to check out; defaults to the repository&#39;s default branch. Unused for &#34;ollama:&#34;. |
| task_description | [string](#string) |  | task_description is what the agent should do. |
| rubric | [string](#string) |  | rubric is the grading criteria for the provider&#39;s outcome-graded loop, e.g. &#34;go build ./... succeeds, go test ./... passes, no TODO(agent) markers remain&#34;. Unused for &#34;ollama:&#34;. |
| project_uuid | [string](#string) |  | project_uuid pins the Rabbit project for an &#34;ollama:&lt;model&gt;&#34; design run: when set, the runner creates every draft ticket in this project and the model is not asked to choose one. Empty leaves the model to match a project by name from the design text. Unused for &#34;aider&#34;. |
| push_branch | [string](#string) |  | push_branch is an optional hint for the branch the run pushes finished work to — sanitized and prefixed with &#34;agent/&#34; server-side (e.g. a ticket key &#34;FOX-7&#34; becomes &#34;agent/fox-7&#34;). A random &#34;agent/&lt;uuid&gt;&#34; is used when empty. Unused for &#34;ollama:&#34;. |
| ticket_uuid | [string](#string) |  | ticket_uuid is the Rabbit ticket the run works on; recorded on the run. |
| model | [string](#string) |  | model is the model an &#34;acp:opencode&#34; run uses, e.g. &#34;opencode-go/qwen3.8-max&#34; (later from the role&#39;s Honeybee model profile). Required for &#34;acp:opencode&#34;; unused by other providers. |
| role | [string](#string) |  | role is the agent role the run plays, e.g. &#34;builder&#34; or &#34;inspector&#34;. It selects the run policy (protected paths, command allowlist, limits) the run is held to; empty is a builder run. |






<a name="schemas-greyseal-services-v1-RunAgentTaskResponse"></a>

### RunAgentTaskResponse



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| data | [schemas.greyseal.v1.AgentRun](#schemas-greyseal-v1-AgentRun) |  |  |






<a name="schemas-greyseal-services-v1-SteerAgentRunRequest"></a>

### SteerAgentRunRequest



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| run_uuid | [string](#string) |  |  |
| message | [string](#string) |  | message is the text sent to the agent as its next prompt. |






<a name="schemas-greyseal-services-v1-SteerAgentRunResponse"></a>

### SteerAgentRunResponse



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| data | [schemas.greyseal.v1.AgentRun](#schemas-greyseal-v1-AgentRun) |  |  |






<a name="schemas-greyseal-services-v1-StreamAgentRunRequest"></a>

### StreamAgentRunRequest



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| uuid | [string](#string) |  |  |





 

 

 


<a name="schemas-greyseal-services-v1-AgentService"></a>

### AgentService


| Method Name | Request Type | Response Type | Description |
| ----------- | ------------ | ------------- | ------------|
| RunAgentTask | [RunAgentTaskRequest](#schemas-greyseal-services-v1-RunAgentTaskRequest) | [RunAgentTaskResponse](#schemas-greyseal-services-v1-RunAgentTaskResponse) | RunAgentTask starts a new agentic coding-task run and returns immediately with its initial state; the run continues asynchronously on the provider&#39;s side. |
| GetAgentRun | [GetAgentRunRequest](#schemas-greyseal-services-v1-GetAgentRunRequest) | [GetAgentRunResponse](#schemas-greyseal-services-v1-GetAgentRunResponse) | GetAgentRun returns the current state of a previously started run. |
| ListAgentRuns | [ListAgentRunsRequest](#schemas-greyseal-services-v1-ListAgentRunsRequest) | [ListAgentRunsResponse](#schemas-greyseal-services-v1-ListAgentRunsResponse) | ListAgentRuns returns runs newest-first, optionally filtered by status. |
| StreamAgentRun | [StreamAgentRunRequest](#schemas-greyseal-services-v1-StreamAgentRunRequest) | [AgentRunEvent](#schemas-greyseal-services-v1-AgentRunEvent) stream | StreamAgentRun streams events for a run as they occur, until the run reaches a terminal status. |
| SteerAgentRun | [SteerAgentRunRequest](#schemas-greyseal-services-v1-SteerAgentRunRequest) | [SteerAgentRunResponse](#schemas-greyseal-services-v1-SteerAgentRunResponse) | SteerAgentRun sends the running agent another prompt. The turn in progress is cancelled and the agent continues with the message. Fails with FAILED_PRECONDITION once the run has finished, and UNIMPLEMENTED for providers that can&#39;t be steered (only &#34;acp:&lt;agent&gt;&#34; can). |
| CancelAgentRun | [CancelAgentRunRequest](#schemas-greyseal-services-v1-CancelAgentRunRequest) | [CancelAgentRunResponse](#schemas-greyseal-services-v1-CancelAgentRunResponse) | CancelAgentRun stops a running run and records the reason as its stop_detail; the run ends with stop_reason &#34;cancelled&#34;. Fails with FAILED_PRECONDITION once the run has finished. |
| GetAgentRunHandoff | [GetAgentRunHandoffRequest](#schemas-greyseal-services-v1-GetAgentRunHandoffRequest) | [GetAgentRunHandoffResponse](#schemas-greyseal-services-v1-GetAgentRunHandoffResponse) | GetAgentRunHandoff returns the run&#39;s handoff and its status. |

 



<a name="schemas_greyseal_v1_services_conversation-proto"></a>
<p align="right"><a href="#top">Top</a></p>

## schemas/greyseal/v1/services/conversation.proto



<a name="schemas-greyseal-services-v1-ChatRequest"></a>

### ChatRequest



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| conversation_uuid | [string](#string) |  |  |
| content | [string](#string) |  |  |
| regenerate | [bool](#bool) |  | regenerate discards the latest draft and drafts again from the same input (Retry). content is ignored. |






<a name="schemas-greyseal-services-v1-ChatResponse"></a>

### ChatResponse
ChatResponse is streamed; each message carries one token or chunk of content.
The final message in the stream includes the fully-populated Message with
resource references and uuid set.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| token | [string](#string) |  |  |
| final_message | [schemas.greyseal.v1.Message](#schemas-greyseal-v1-Message) |  | final_message is populated only on the last streamed response. |






<a name="schemas-greyseal-services-v1-CreateConversationRequest"></a>

### CreateConversationRequest



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| title | [string](#string) |  | title is optional; left blank it can be auto-generated after the first exchange. |
| resource_uuids | [string](#string) | repeated | resource_uuids optionally scopes retrieval to specific resources. |






<a name="schemas-greyseal-services-v1-CreateConversationResponse"></a>

### CreateConversationResponse



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| data | [schemas.greyseal.v1.Conversation](#schemas-greyseal-v1-Conversation) |  |  |






<a name="schemas-greyseal-services-v1-DeleteConversationRequest"></a>

### DeleteConversationRequest



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| uuid | [string](#string) |  |  |






<a name="schemas-greyseal-services-v1-DeleteConversationResponse"></a>

### DeleteConversationResponse







<a name="schemas-greyseal-services-v1-GetConversationRequest"></a>

### GetConversationRequest



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| uuid | [string](#string) |  |  |






<a name="schemas-greyseal-services-v1-GetConversationResponse"></a>

### GetConversationResponse



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| data | [schemas.greyseal.v1.Conversation](#schemas-greyseal-v1-Conversation) |  |  |






<a name="schemas-greyseal-services-v1-KeepDraftRequest"></a>

### KeepDraftRequest



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| conversation_uuid | [string](#string) |  |  |
| message_uuid | [string](#string) |  |  |
| project_uuid | [string](#string) |  | project_uuid is the Remora project a design or tickets draft is created in. |
| product_uuid | [string](#string) |  | product_uuid is the Remora product a discovery draft is created under. |
| design_uuid | [string](#string) |  | design_uuid optionally links kept tickets to a design. |
| narwhal_doc_uuid | [string](#string) |  | narwhal_doc_uuid optionally links a kept design back to the discovery doc it was drafted from. |






<a name="schemas-greyseal-services-v1-KeepDraftResponse"></a>

### KeepDraftResponse



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| data | [schemas.greyseal.v1.Message](#schemas-greyseal-v1-Message) |  | data is the draft message with kept_ref set. |






<a name="schemas-greyseal-services-v1-ListConversationsRequest"></a>

### ListConversationsRequest



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| count | [int32](#int32) | optional |  |
| cursor | [string](#string) | optional |  |






<a name="schemas-greyseal-services-v1-ListConversationsResponse"></a>

### ListConversationsResponse



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| data | [schemas.greyseal.v1.Conversation](#schemas-greyseal-v1-Conversation) | repeated | Returns conversations without their messages for efficiency. |
| cursor | [string](#string) |  |  |
| count | [int32](#int32) |  |  |






<a name="schemas-greyseal-services-v1-SubmitFeedbackRequest"></a>

### SubmitFeedbackRequest



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| message_uuid | [string](#string) |  |  |
| feedback | [int32](#int32) |  | feedback: -1 negative, 0 neutral, 1 positive. |






<a name="schemas-greyseal-services-v1-SubmitFeedbackResponse"></a>

### SubmitFeedbackResponse







<a name="schemas-greyseal-services-v1-UpdateConversationRequest"></a>

### UpdateConversationRequest



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| uuid | [string](#string) |  |  |
| title | [string](#string) | optional | Fields that can be mutated after creation. |
| resource_uuids | [string](#string) | repeated |  |






<a name="schemas-greyseal-services-v1-UpdateConversationResponse"></a>

### UpdateConversationResponse



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| data | [schemas.greyseal.v1.Conversation](#schemas-greyseal-v1-Conversation) |  |  |





 

 

 


<a name="schemas-greyseal-services-v1-ConversationService"></a>

### ConversationService


| Method Name | Request Type | Response Type | Description |
| ----------- | ------------ | ------------- | ------------|
| CreateConversation | [CreateConversationRequest](#schemas-greyseal-services-v1-CreateConversationRequest) | [CreateConversationResponse](#schemas-greyseal-services-v1-CreateConversationResponse) |  |
| GetConversation | [GetConversationRequest](#schemas-greyseal-services-v1-GetConversationRequest) | [GetConversationResponse](#schemas-greyseal-services-v1-GetConversationResponse) |  |
| ListConversations | [ListConversationsRequest](#schemas-greyseal-services-v1-ListConversationsRequest) | [ListConversationsResponse](#schemas-greyseal-services-v1-ListConversationsResponse) |  |
| UpdateConversation | [UpdateConversationRequest](#schemas-greyseal-services-v1-UpdateConversationRequest) | [UpdateConversationResponse](#schemas-greyseal-services-v1-UpdateConversationResponse) |  |
| DeleteConversation | [DeleteConversationRequest](#schemas-greyseal-services-v1-DeleteConversationRequest) | [DeleteConversationResponse](#schemas-greyseal-services-v1-DeleteConversationResponse) |  |
| Chat | [ChatRequest](#schemas-greyseal-services-v1-ChatRequest) | [ChatResponse](#schemas-greyseal-services-v1-ChatResponse) stream | Chat sends a user message and streams back the assistant response token by token. |
| KeepDraft | [KeepDraftRequest](#schemas-greyseal-services-v1-KeepDraftRequest) | [KeepDraftResponse](#schemas-greyseal-services-v1-KeepDraftResponse) | KeepDraft writes a draft message to Remora and records where it went. |
| SubmitFeedback | [SubmitFeedbackRequest](#schemas-greyseal-services-v1-SubmitFeedbackRequest) | [SubmitFeedbackResponse](#schemas-greyseal-services-v1-SubmitFeedbackResponse) | SubmitFeedback records user feedback on an assistant message. |

 



<a name="schemas_greyseal_v1_services_draft-proto"></a>
<p align="right"><a href="#top">Top</a></p>

## schemas/greyseal/v1/services/draft.proto



<a name="schemas-greyseal-services-v1-DraftDocumentChunk"></a>

### DraftDocumentChunk



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| token | [string](#string) |  | token is the next piece of markdown; empty on the final message. |
| done | [bool](#bool) |  |  |
| body | [string](#string) |  | body is the complete draft, set on the final message only. Empty for DRAFT_KIND_TICKETS, which carries its result in tickets instead. |
| specs | [ProposedSpec](#schemas-greyseal-services-v1-ProposedSpec) | repeated |  |
| tickets | [ProposedTicket](#schemas-greyseal-services-v1-ProposedTicket) | repeated |  |






<a name="schemas-greyseal-services-v1-DraftDocumentRequest"></a>

### DraftDocumentRequest



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| kind | [DraftKind](#schemas-greyseal-services-v1-DraftKind) |  |  |
| title | [string](#string) |  |  |
| source | [string](#string) |  | source is the material to draft from, as markdown: the originating request, the parent discovery doc, the product&#39;s system doc. |
| current | [string](#string) |  | current is the draft&#39;s existing body, if any, to improve on rather than start over. |
| proto_package | [string](#string) |  | proto_package is the proto package every file of the service shares (DRAFT_KIND_PROTO only), e.g. &#34;shipping&#34;. |






<a name="schemas-greyseal-services-v1-ProposedSpec"></a>

### ProposedSpec
ProposedSpec is one domain object from a design draft&#39;s &#34;Domain objects&#34;
table — the machine-readable input rabbit Specs are created from.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| name | [string](#string) |  |  |
| operation | [string](#string) |  | operation: &#34;create&#34; | &#34;modify&#34; | &#34;deprecate&#34;. |
| depends_on | [string](#string) | repeated | depends_on names other proposed specs in the same draft. |






<a name="schemas-greyseal-services-v1-ProposedTicket"></a>

### ProposedTicket
ProposedTicket is one row from a DRAFT_KIND_TICKETS draft&#39;s ticket table —
the machine-readable input rabbit Tickets are created from.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| title | [string](#string) |  |  |
| body | [string](#string) |  |  |
| acceptance_criteria | [string](#string) | repeated |  |
| depends_on | [string](#string) | repeated | depends_on names other proposed tickets in the same draft. |





 


<a name="schemas-greyseal-services-v1-DraftKind"></a>

### DraftKind


| Name | Number | Description |
| ---- | ------ | ----------- |
| DRAFT_KIND_UNSPECIFIED | 0 |  |
| DRAFT_KIND_DISCOVERY | 1 |  |
| DRAFT_KIND_DESIGN | 2 |  |
| DRAFT_KIND_PROTO | 3 | A .proto for one domain object (a design Spec), in the shape beaver&#39;s generator consumes. title is the Spec name; proto_package is required. |
| DRAFT_KIND_TICKETS | 4 | A set of implementation tickets for a design. title is the design&#39;s title; the final chunk&#39;s tickets field carries the parsed proposals instead of (in addition to) a single document body. |


 

 


<a name="schemas-greyseal-services-v1-DraftService"></a>

### DraftService
DraftService writes first drafts of planning documents — discovery docs,
designs, proto specs and implementation tickets — in the house templates,
from source material the caller supplies. It never stores anything: the
caller reviews the draft and saves it to the owning service (narwhal,
rabbit).

| Method Name | Request Type | Response Type | Description |
| ----------- | ------------ | ------------- | ------------|
| DraftDocument | [DraftDocumentRequest](#schemas-greyseal-services-v1-DraftDocumentRequest) | [DraftDocumentChunk](#schemas-greyseal-services-v1-DraftDocumentChunk) stream | DraftDocument streams the draft&#39;s markdown as it is generated. The final message has done=true and carries the full body, plus proposed specs parsed from a design&#39;s &#34;Domain objects&#34; section, or proposed tickets parsed from a DRAFT_KIND_TICKETS draft&#39;s ticket table. |

 



<a name="schemas_greyseal_v1_services_resource-proto"></a>
<p align="right"><a href="#top">Top</a></p>

## schemas/greyseal/v1/services/resource.proto



<a name="schemas-greyseal-services-v1-DeleteResourceRequest"></a>

### DeleteResourceRequest



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| uuid | [string](#string) |  |  |






<a name="schemas-greyseal-services-v1-DeleteResourceResponse"></a>

### DeleteResourceResponse







<a name="schemas-greyseal-services-v1-GetResourceRequest"></a>

### GetResourceRequest



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| uuid | [string](#string) |  |  |






<a name="schemas-greyseal-services-v1-GetResourceResponse"></a>

### GetResourceResponse



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| data | [schemas.greyseal.v1.Resource](#schemas-greyseal-v1-Resource) |  |  |






<a name="schemas-greyseal-services-v1-IngestResourceRequest"></a>

### IngestResourceRequest



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| data | [schemas.greyseal.v1.Resource](#schemas-greyseal-v1-Resource) |  |  |






<a name="schemas-greyseal-services-v1-IngestResourceResponse"></a>

### IngestResourceResponse



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| data | [schemas.greyseal.v1.Resource](#schemas-greyseal-v1-Resource) |  |  |






<a name="schemas-greyseal-services-v1-ListResourcesRequest"></a>

### ListResourcesRequest



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| count | [int32](#int32) | optional |  |
| cursor | [string](#string) | optional |  |






<a name="schemas-greyseal-services-v1-ListResourcesResponse"></a>

### ListResourcesResponse



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| data | [schemas.greyseal.v1.Resource](#schemas-greyseal-v1-Resource) | repeated |  |
| cursor | [string](#string) |  |  |
| count | [int32](#int32) |  |  |





 

 

 


<a name="schemas-greyseal-services-v1-ResourceService"></a>

### ResourceService


| Method Name | Request Type | Response Type | Description |
| ----------- | ------------ | ------------- | ------------|
| IngestResource | [IngestResourceRequest](#schemas-greyseal-services-v1-IngestResourceRequest) | [IngestResourceResponse](#schemas-greyseal-services-v1-IngestResourceResponse) | IngestResource ingests a magpie resource, chunks it, and stores embeddings. |
| GetResource | [GetResourceRequest](#schemas-greyseal-services-v1-GetResourceRequest) | [GetResourceResponse](#schemas-greyseal-services-v1-GetResourceResponse) |  |
| ListResources | [ListResourcesRequest](#schemas-greyseal-services-v1-ListResourcesRequest) | [ListResourcesResponse](#schemas-greyseal-services-v1-ListResourcesResponse) |  |
| DeleteResource | [DeleteResourceRequest](#schemas-greyseal-services-v1-DeleteResourceRequest) | [DeleteResourceResponse](#schemas-greyseal-services-v1-DeleteResourceResponse) |  |

 



<a name="schemas_greyseal_v1_services_task-proto"></a>
<p align="right"><a href="#top">Top</a></p>

## schemas/greyseal/v1/services/task.proto



<a name="schemas-greyseal-services-v1-RunTaskEvent"></a>

### RunTaskEvent



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| progress | [TaskProgress](#schemas-greyseal-services-v1-TaskProgress) |  |  |
| result_json | [string](#string) |  | result_json is the validated reply, sent once. |
| complete | [TaskComplete](#schemas-greyseal-services-v1-TaskComplete) |  |  |






<a name="schemas-greyseal-services-v1-RunTaskRequest"></a>

### RunTaskRequest



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| role | [string](#string) |  | role is the role&#39;s slug, e.g. &#34;andre.briefing.compose&#34;. |
| caller | [string](#string) |  | caller names the calling service, e.g. &#34;sealion&#34;; roles may restrict it. |
| input | [string](#string) |  | input is the task&#39;s main material (a packet, a draft, an article). |
| context | [TaskContextDoc](#schemas-greyseal-services-v1-TaskContextDoc) | repeated | context is labelled reference material (style guide, glossary...). |
| output_schema | [string](#string) |  | output_schema is a JSON Schema the reply must match. Empty uses the role&#39;s default schema; a role without one then fails INVALID_ARGUMENT. |
| images | [bytes](#bytes) | repeated | images are for vision roles only; none exist yet. |
| idempotency_key | [string](#string) |  | idempotency_key identifies the caller&#39;s unit of work (for example &#34;candidate:42&#34;). RunTask stores nothing, so it is used for tracing and debug logs only; deduplication stays with the caller. |






<a name="schemas-greyseal-services-v1-TaskComplete"></a>

### TaskComplete



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| role | [string](#string) |  |  |
| model | [string](#string) |  | model is the LiteLLM alias the role named. |
| prompt_tokens | [int32](#int32) |  |  |
| completion_tokens | [int32](#int32) |  |  |
| duration_ms | [int64](#int64) |  |  |
| attempts | [int32](#int32) |  |  |






<a name="schemas-greyseal-services-v1-TaskContextDoc"></a>

### TaskContextDoc



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| label | [string](#string) |  |  |
| text | [string](#string) |  |  |
| source_uuid | [string](#string) |  |  |






<a name="schemas-greyseal-services-v1-TaskProgress"></a>

### TaskProgress



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| stage | [string](#string) |  | stage: &#34;calling_model&#34; | &#34;invalid_reply&#34; (a retry follows). |
| message | [string](#string) |  |  |
| attempt | [int32](#int32) |  |  |





 

 

 


<a name="schemas-greyseal-services-v1-TaskService"></a>

### TaskService
TaskService runs one-shot, role-named, schema-constrained model calls for
other services (fox, blue-jay, sheep, loggerhead, sea-lion). The caller
sends inputs and context, never prompts: each role&#39;s prompt and model
alias live in grey-seal&#39;s role catalog (YAML today, Honeybee slugs later).

RunTask is stateless. No conversation is created, nothing is stored and
the input is never logged at info level. Every request goes through the
LiteLLM gateway with the output schema as structured output, and the
reply is validated against that schema before it is returned. A model
failure or a reply that never validates ends the stream with an error;
errors are never swallowed.

| Method Name | Request Type | Response Type | Description |
| ----------- | ------------ | ------------- | ------------|
| RunTask | [RunTaskRequest](#schemas-greyseal-services-v1-RunTaskRequest) | [RunTaskEvent](#schemas-greyseal-services-v1-RunTaskEvent) stream | RunTask streams progress, then exactly one result_json, then complete. Errors: NOT_FOUND for an unknown role; INVALID_ARGUMENT for a missing or uncompilable schema or an empty input; PERMISSION_DENIED when the role does not allow the caller; UNIMPLEMENTED for images (no vision role yet); UNAVAILABLE when the gateway or model fails; INTERNAL when the model&#39;s replies never match the schema. |

 



<a name="schemas_greyseal_v1_worktype-proto"></a>
<p align="right"><a href="#top">Top</a></p>

## schemas/greyseal/v1/worktype.proto



<a name="schemas-greyseal-v1-WorkType"></a>

### WorkType
WorkType is a kind of work a conversation can be about, defined in yaml.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| id | [string](#string) |  | id is the stable identifier stored on a conversation, e.g. &#34;design&#34;. |
| label | [string](#string) |  | label is the display name offered in the welcome message. |
| prompt | [string](#string) |  | prompt is what the assistant asks after this type is chosen. |
| draft_kind | [string](#string) |  | draft_kind is set (discovery, design, tickets) when the type produces a draft the user can keep or retry; empty for plain chat types. |





 

 

 

 



<a name="schemas_greyseal_v1_services_worktype-proto"></a>
<p align="right"><a href="#top">Top</a></p>

## schemas/greyseal/v1/services/worktype.proto



<a name="schemas-greyseal-services-v1-ListWorkTypesRequest"></a>

### ListWorkTypesRequest







<a name="schemas-greyseal-services-v1-ListWorkTypesResponse"></a>

### ListWorkTypesResponse



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| data | [schemas.greyseal.v1.WorkType](#schemas-greyseal-v1-WorkType) | repeated |  |





 

 

 


<a name="schemas-greyseal-services-v1-WorkTypeService"></a>

### WorkTypeService


| Method Name | Request Type | Response Type | Description |
| ----------- | ------------ | ------------- | ------------|
| ListWorkTypes | [ListWorkTypesRequest](#schemas-greyseal-services-v1-ListWorkTypesRequest) | [ListWorkTypesResponse](#schemas-greyseal-services-v1-ListWorkTypesResponse) | ListWorkTypes returns the work types offered when starting a chat. |

 



## Scalar Value Types

| .proto Type | Notes | C++ | Java | Python | Go | C# | PHP | Ruby |
| ----------- | ----- | --- | ---- | ------ | -- | -- | --- | ---- |
| <a name="double" /> double |  | double | double | float | float64 | double | float | Float |
| <a name="float" /> float |  | float | float | float | float32 | float | float | Float |
| <a name="int32" /> int32 | Uses variable-length encoding. Inefficient for encoding negative numbers – if your field is likely to have negative values, use sint32 instead. | int32 | int | int | int32 | int | integer | Bignum or Fixnum (as required) |
| <a name="int64" /> int64 | Uses variable-length encoding. Inefficient for encoding negative numbers – if your field is likely to have negative values, use sint64 instead. | int64 | long | int/long | int64 | long | integer/string | Bignum |
| <a name="uint32" /> uint32 | Uses variable-length encoding. | uint32 | int | int/long | uint32 | uint | integer | Bignum or Fixnum (as required) |
| <a name="uint64" /> uint64 | Uses variable-length encoding. | uint64 | long | int/long | uint64 | ulong | integer/string | Bignum or Fixnum (as required) |
| <a name="sint32" /> sint32 | Uses variable-length encoding. Signed int value. These more efficiently encode negative numbers than regular int32s. | int32 | int | int | int32 | int | integer | Bignum or Fixnum (as required) |
| <a name="sint64" /> sint64 | Uses variable-length encoding. Signed int value. These more efficiently encode negative numbers than regular int64s. | int64 | long | int/long | int64 | long | integer/string | Bignum |
| <a name="fixed32" /> fixed32 | Always four bytes. More efficient than uint32 if values are often greater than 2^28. | uint32 | int | int | uint32 | uint | integer | Bignum or Fixnum (as required) |
| <a name="fixed64" /> fixed64 | Always eight bytes. More efficient than uint64 if values are often greater than 2^56. | uint64 | long | int/long | uint64 | ulong | integer/string | Bignum |
| <a name="sfixed32" /> sfixed32 | Always four bytes. | int32 | int | int | int32 | int | integer | Bignum or Fixnum (as required) |
| <a name="sfixed64" /> sfixed64 | Always eight bytes. | int64 | long | int/long | int64 | long | integer/string | Bignum |
| <a name="bool" /> bool |  | bool | boolean | boolean | bool | bool | boolean | TrueClass/FalseClass |
| <a name="string" /> string | A string must always contain UTF-8 encoded or 7-bit ASCII text. | string | String | str/unicode | string | string | string | String (UTF-8) |
| <a name="bytes" /> bytes | May contain any arbitrary sequence of bytes. | string | ByteString | str | []byte | ByteString | string | String (ASCII-8BIT) |

