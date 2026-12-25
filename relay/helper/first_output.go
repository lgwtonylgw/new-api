package helper

import "github.com/tidwall/gjson"

// Ignore role-only, heartbeat, reasoning and usage frames. Observe the wire
// payload before protocol conversion, without retaining any content.
func hasModelOutput(data string) bool {
	event := gjson.Parse(data)
	switch event.Get("type").String() {
	case "response.output_text.delta", "response.function_call_arguments.delta":
		return event.Get("delta").String() != ""
	case "response.output_item.added":
		return event.Get("item.type").String() == "function_call" && event.Get("item.name").String() != ""
	case "content_block_start":
		return event.Get("content_block.text").String() != "" || event.Get("content_block.type").String() == "tool_use"
	case "content_block_delta":
		return event.Get("delta.text").String() != "" || event.Get("delta.partial_json").String() != ""
	}
	for _, choice := range event.Get("choices").Array() {
		for _, path := range []string{"text", "delta.content", "delta.tool_calls.0.function.name", "delta.tool_calls.0.function.arguments", "delta.function_call.name", "delta.function_call.arguments"} {
			if value := choice.Get(path); value.Type == gjson.String && value.Str != "" {
				return true
			}
		}
	}
	for _, candidate := range event.Get("candidates").Array() {
		for _, part := range candidate.Get("content.parts").Array() {
			if !part.Get("thought").Bool() && (part.Get("text").String() != "" || part.Get("functionCall.name").String() != "") {
				return true
			}
		}
	}
	return false
}
