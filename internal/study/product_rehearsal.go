package study

import (
	"encoding/json"
	"fmt"
)

// ProductRehearsal constructs non-human examples only. Every declared hash
// resolves to a distinct synthetic manifest, including failure observations.
func ProductRehearsal() (map[string][]byte, map[string][]byte) {
	docs := map[string][]byte{}
	proofs := map[string][]byte{}
	proof := func(name string) string {
		data := []byte("synthetic fixture only: " + name + "\n")
		digest := behaviorDigest(data)
		proofs[digest] = data
		return digest
	}
	save := func(name string, value any) string {
		data, err := json.MarshalIndent(value, "", "  ")
		if err != nil {
			panic(err)
		}
		docs[name] = append(data, '\n')
		return behaviorDigest(docs[name])
	}
	p := productPlan{Version: 1, Source: "synthetic", Hardware: proof("hardware"), Authorization: proof("permission fixture"), Limit: 900000,
		Products: []productBuild{{"fixture-a", "1.0", proof("a")}, {"fixture-b", "2.1", proof("b")}}}
	labels := productTruth{Adjudicator: fmt.Sprintf("%032x", 99)}
	enrollment := productEnrollment{Source: p.Source}
	responses := productResponses{Source: p.Source}
	for group, task := range []string{"normal-receipt", "archive-review"} {
		cases := []string{proof(task + "-first"), proof(task + "-second")}
		labels.Tasks = append(labels.Tasks, productTask{task, []string{"http", "combined"}[group], proof(task + "-criteria"), cases, []string{"linked", "separate"}})
		for slot := range 4 {
			id := fmt.Sprintf("%032x", group*4+slot+1)
			p.Seats = append(p.Seats, productSeat{id, task, p.Products[slot%2].Product})
			enrollment.Register = append(enrollment.Register, productConsent{id, false, false, proof("registration-" + id)})
			for n := range 2 {
				index := (slot + n) % 2
				if slot == 3 && n == 1 {
					continue
				}
				row := productObservation{id, task, p.Products[index], p.Hardware, n + 1, cases[n], "completed", labels.Tasks[group].Answers[n], 36000 + 2000*group + 1000*slot - 4000*index, proof(fmt.Sprintf("observation-%s-%d", id, n))}
				switch {
				case slot == 2 && n == 0 && group == 0:
					row.Status, row.Answer = "failed", ""
				case slot == 2 && n == 0:
					row.Status, row.Answer, row.Elapsed = "not_applicable", "", 0
				case group == 0 && slot == 1 && n == 0:
					row.Answer = "unknown"
				case group == 1 && slot == 0 && n == 1:
					row.Answer = "linked"
				}
				responses.Rows = append(responses.Rows, row)
			}
		}
	}
	p.Truth = save("truth.json", labels)
	enrollment.Plan = save("plan.json", p)
	responses.Plan = enrollment.Plan
	save("register.json", enrollment)
	save("responses.json", responses)
	return docs, proofs
}
