package llm

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/bizsim"
)

func TestSceneCommitFocus(t *testing.T) {
	// The prompt must describe the fields without supplying a copyable answer.
	if strings.Contains(sceneInstruction, "[[") || strings.Contains(sceneInstruction, "{\"seconds\"") {
		t.Fatal("numeric plan exemplar in model prompt")
	}
	now := time.Unix(1800000000, 0)
	input := SceneFeedback{
		Deployed:  map[string]int{"hospitality": 1, "manufacturing": 1},
		Observed:  map[string][3]int{"manufacturing": {5, 5, 5}},
		Committed: map[string][3]int{"hospitality": {2, 1, 1}, "private-marker": {4, 3, 5}, "support": {5, 5, 5}},
	}
	f, ok := sceneContext(input, now)
	if !ok || len(f.Focus) != 1 || f.Focus[0] != 3 || f.Committed[0] != nil || f.Observed[0] == nil {
		t.Fatal("preflight or inactive group displaced confirmed activity")
	}
	raw, err := json.Marshal(f)
	if err != nil || strings.Contains(string(raw), "private-marker") {
		t.Fatal("untrusted group in prompt")
	}
	const answer = `{"seconds":60,"loads":[[40,50],[25,35],[32,42],[22,30],[50,60],[30,40]],"events":[[3,2,0,6,20,0],[1,1,2,4,15,1]]}`
	for _, sample := range []struct {
		reply  string
		accept bool
	}{
		{answer, true},
		{strings.Replace(answer, "[3,2,0,6,20,0],[1,1", "[1,2,0,6,20,0],[3,1", 1), false},
		{strings.Replace(answer, "[3,2,0,6,20,0],[1,1", "[1,2,0,6,20,0],[2,1", 1), false},
		{strings.Replace(answer, "[25,35],[32,42],[22,30],[50,60],[30,40]", "[40,50],[40,50],[40,50],[40,50],[40,50]", 1), false},
	} {
		out := bizsim.Scene{Version: 1, Seed: 7, StartUnix: now.Unix()}
		if decodeScene([]byte(sample.reply), f, nil, &out) != sample.accept {
			t.Fatal("incorrect focus or demand validation")
		}
	}
	input.Committed["hospitality"] = [3]int{1, 6, 0}
	if _, ok := sceneContext(input, now); ok {
		t.Fatal("unbounded band accepted")
	}
}
