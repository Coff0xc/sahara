package sensor

import (
	"github.com/Coff0xc/sahara/internal/bizsim"
	"github.com/Coff0xc/sahara/internal/model"
)

func validEnvironmentInput(language, offset string) bool {
	return model.ValidEnvironmentPair(language, offset)
}

// This optional declaration is outside the business command and its receipt.
// It cannot change the reducer, consume a receipt, or accompany a replay.
func businessWithEnvironment(cmd businessHTTPCommand, result bizsim.Result) *model.SimFlow {
	flow := model.NewBusinessResult(cmd.Action, result)
	if result.Status == 200 && result.Code == "ok" && !result.Replayed && result.Record != nil &&
		flow.Group != "" && cmd.RequestID != "" && flow.Action != "transition" &&
		flow.Action != "list" && flow.Action != "history" && validEnvironmentInput(cmd.selfLanguage, cmd.selfTime) {
		flow.SelfLanguage, flow.SelfTime = cmd.selfLanguage, cmd.selfTime
	}
	return flow
}
