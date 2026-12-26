package server

import (
	"context"
	"errors"
	"strings"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/internal/dingtalk"
	"github.com/yetone/alma/server-go/internal/toolgen"
	"github.com/yetone/alma/server-go/internal/turnprep"
)

// Use the direct model adapter, without turn preparation, thread persistence,
// tool registration, file parts, plugins, MCP, or a fallback to the Node agent.
func dingtalkMemberText(gen *toolgen.Service) dingtalk.MemberText {
	return func(ctx context.Context, model string, history []dingtalk.Exchange, text string) (string, error) {
		providerID, modelID, ok := turnprep.SplitModel(model)
		if !ok || providerID == "acp" {
			return "", errors.New("unsupported member model")
		}
		m, err := gen.Model(ctx, providerID, modelID, toolgen.Usage{Purpose: "chat"})
		if err != nil || m == nil || strings.HasPrefix(m.Provider(), "google") {
			return "", errors.New("member model unavailable")
		}
		messages := make([]ai.ModelMessage, 0, len(history)*2+1)
		for _, turn := range history {
			messages = append(messages, ai.ModelMessage{Role: "user", Content: turn.Question}, ai.ModelMessage{Role: "assistant", Content: turn.Answer})
		}
		messages = append(messages, ai.ModelMessage{Role: "user", Content: text})
		limit := 2048
		result, err := ai.GenerateText(ctx, ai.GenerateTextOptions{
			Model: m,
			PromptOptions: ai.PromptOptions{
				Instructions: ai.InstructionsText("Reply in the user's language. Text chat only. You cannot use tools, access files or perform actions."),
				Messages:     messages,
			},
			CallSettings: ai.CallSettings{MaxOutputTokens: &limit},
		})
		if err != nil || result == nil || len(result.Steps) != 1 || len(result.ToolCalls()) != 0 || len(result.ToolResults()) != 0 {
			return "", errors.New("no member text response")
		}
		return result.Text(), nil
	}
}
