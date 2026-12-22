package job

import "encoding/json"

// Object is the task's synthetic business state. A protocol's decision board
// can change independently after a verified handoff, while this view stays shared.
type Object struct {
	ID       string  `json:"id"`
	Kind     string  `json:"kind"`
	Name     string  `json:"name"`
	Revision int     `json:"revision"`
	Scenario string  `json:"scenario_version"`
	Expires  float64 `json:"expires_at"`
}

func ReadObject(body string) (Object, bool) {
	var document struct {
		Object Object `json:"object"`
	}
	if json.Unmarshal([]byte(body), &document) != nil || document.Object.ID == "" {
		return Object{}, false
	}
	return document.Object, true
}
