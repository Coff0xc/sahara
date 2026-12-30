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
	const answer = `{"seconds":60,"loads":[[40,50,1,20],[25,35,2,30],[32,42,3,15],[22,30,1,10],[50,60,1,30],[30,40,2,20]],"events":[[3,2,0,6,20,0],[1,1,2,4,15,1]]}`
	for _, sample := range []struct {
		reply  string
		accept bool
	}{
		{answer, true},
		{strings.Replace(answer, "[3,2,0,6,20,0],[1,1", "[1,2,0,6,20,0],[3,1", 1), false},
		{strings.Replace(answer, "[3,2,0,6,20,0],[1,1", "[1,2,0,6,20,0],[2,1", 1), false},
		{strings.Replace(answer, "32,42,3,15", "32,42", 1), false},
		{strings.Replace(answer, "32,42,3,15", "32,42,4,15", 1), false},
		{strings.Replace(answer, "32,42,3,15", "32,42,1,61", 1), false},
		{strings.Replace(answer, "32,42,3,15", "32,42,0,0", 1), false},
		{strings.Replace(answer, "[25,35,2,30],[32,42,3,15],[22,30,1,10],[50,60,1,30],[30,40,2,20]", "[40,50,2,30],[40,50,3,15],[40,50,1,10],[40,50,1,30],[40,50,2,20]", 1), false},
	} {
		out := bizsim.Scene{Version: 1, Seed: 7, StartUnix: now.Unix()}
		if decodeScene([]byte(sample.reply), f, nil, &out) != sample.accept {
			t.Fatal("incorrect focus or demand validation")
		}
	}
	input.Reviews = map[string][3]int{"hospitality": {0, 1, 0}}
	f, ok = sceneContext(input, now)
	out := bizsim.Scene{Version: 1, Seed: 7, StartUnix: now.Unix()}
	if !ok || f.Reviews[2] == nil || !decodeScene([]byte(answer), f, nil, &out) || out.Industries[2].ReviewPercent != 25 {
		t.Fatal("confirmed isolation did not affect review floor")
	}
	input.Active = &out
	input.Reviews["hospitality"] = [3]int{0, 1, 1}
	f, ok = sceneContext(input, now)
	next := bizsim.Scene{Version: 2, Seed: 8, StartUnix: now.Unix()}
	if !ok || f.Prior[2] != [4]int{32, 42, 3, 25} || !decodeScene([]byte(answer), f, &out, &next) || next.Industries[2].ReviewPercent != 15 {
		t.Fatal("missing prior policy or review response")
	}
	input.Reviews["hospitality"] = [3]int{0, 2, 0}
	if _, ok := sceneContext(input, now); ok {
		t.Fatal("accepted more reviews than confirmed updates")
	}
	input.Committed["hospitality"] = [3]int{1, 6, 0}
	if _, ok := sceneContext(input, now); ok {
		t.Fatal("unbounded band accepted")
	}
}
