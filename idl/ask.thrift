// ask.thrift —— 审查问答 HTTP 面（与 MCP ask_argus 同源 ReviewQA）。
namespace go argus

// AskReviewRequest 查询某 PR 最近审查结论 / 追问。
struct AskReviewRequest {
    1: required string platform
    2: required string owner
    3: required string repo
    4: required string number
    5: optional string question   // 空 = 取最新结论；非空 = 基于报告回答
}

// AskLatestRequest GET /ask/review 的 query 绑定（hz 单参数约束）。
struct AskLatestRequest {
    1: required string platform
    2: required string owner
    3: required string repo
    4: required string number
}

struct AskReviewResponse {
    1: bool ok
    2: optional string answer              // 追问回答（markdown）
    3: optional map<string, string> review // 最新结论 LatestReview 投影（verdict/report/findings/…）
    4: string message
}

// —— 控制台问答工作台（v9.5.0 ConsoleAskService；read 档）——

// ConsoleAskStreamResponse POST /ask/stream 路由锚点（响应为 raw SSE 流，
// handler 直接写 hertzsse；先例同 task.EventsResponse）。
struct ConsoleAskStreamResponse {}

// ConsoleAskStreamRequest POST /ask/stream：流式问答（SSE 响应）。
struct ConsoleAskStreamRequest {
    1: required string platform
    2: required string owner
    3: required string repo
    4: required string number
    5: required string question
}

// ConsoleAskHistoryRequest GET /ask/history 的 query 绑定（hz 单参数约束）。
struct ConsoleAskHistoryRequest {
    1: required string platform
    2: required string owner
    3: required string repo
    4: required string number
}

// ConsoleAskTurn 单轮问答（历史回灌行；与 storage.QATurn 对账）。
struct ConsoleAskTurn {
    1: required string question
    2: required string answer
    3: optional string at
}

// ConsoleAskHistoryResponse GET /ask/history：会话历史回灌。
struct ConsoleAskHistoryResponse {
    1: required bool ok
    2: required list<ConsoleAskTurn> turns
    3: optional string summary
    4: string message
}

// ConsoleAskClearRequest POST /ask/session/clear：清空当前用户该 PR 的会话。
struct ConsoleAskClearRequest {
    1: required string platform
    2: required string owner
    3: required string repo
    4: required string number
}

// ConsoleAskClearResponse POST /ask/session/clear 的响应。
struct ConsoleAskClearResponse {
    1: required bool cleared
    2: string message
}
