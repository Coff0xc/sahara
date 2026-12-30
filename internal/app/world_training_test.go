package app

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/world"
)

func TestWorldTrainingCLI(t *testing.T) {
	root, err := privatefile.MkdirTemp(t.TempDir(), "training-cli-")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "state")
	write := func(name string, value any) string {
		t.Helper()
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(root, name)
		if err := privatefile.WriteExclusive(path, raw); err != nil {
			t.Fatal(err)
		}
		return path
	}
	spec := world.TrainingSpec{Version: world.TrainingVersion, WorldID: "world-cli-training", Site: "synthetic-training", Clock: 1800000000,
		Courses: []world.TrainingCourseSpec{{ID: "course-test", Capacity: 1, Starts: 1800003600, Ends: 1800007200, InstructorID: "actor-instructor", AssessorID: "actor-assessor", PassPercent: 80, Modules: []world.TrainingModuleSpec{{ID: "module-test", MinMinutes: 5}}}}}
	tokens, credentials := map[string]string{}, map[world.LedgerRole]string{}
	for i, role := range []world.LedgerRole{world.TrainingLearner, world.TrainingRegistrar, world.TrainingInstructor, world.TrainingAssessor, world.LedgerScheduler, world.LedgerAdmin, world.LedgerAuditor} {
		id := "actor-" + string(role)
		spec.Actors = append(spec.Actors, world.LedgerActorSpec{ID: id, Role: role})
		token := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{byte(i + 1)}, 32))
		tokens[id] = token
		credentials[role] = write(id+".json", world.LedgerCredential{Actor: id, Token: token})
	}
	invoke := func(want error, args ...string) []byte {
		t.Helper()
		var out, diag bytes.Buffer
		err := Run(t.Context(), append([]string{"world", "training"}, args...), &out, &diag)
		if !errors.Is(err, want) {
			t.Fatalf("%v: %v %s", args, err, diag.String())
		}
		if want != nil && out.Len() != 0 {
			t.Fatal("denied training command returned output")
		}
		for _, token := range tokens {
			if bytes.Contains(out.Bytes(), []byte(token)) || bytes.Contains(diag.Bytes(), []byte(token)) {
				t.Fatal("credential leaked")
			}
		}
		return out.Bytes()
	}
	var verification world.LedgerVerification
	if err := json.Unmarshal(invoke(nil, "init", "--state-dir", dir, "--spec", write("spec.json", spec), "--tokens", write("tokens.json", tokens)), &verification); err != nil || verification.Events != 0 {
		t.Fatal("invalid training genesis")
	}
	request := write("request.json", world.TrainingCommand{ID: "cmd-request", Action: world.TrainingRequest, EnrollmentID: "enrollment-test", CourseID: "course-test"})
	invoke(world.ErrLedgerPermission, "apply", "--state-dir", dir, "--credential", credentials[world.TrainingRegistrar], "--command", request)
	var preview world.TrainingPreview
	if err := json.Unmarshal(invoke(nil, "preview", "--state-dir", dir, "--credential", credentials[world.TrainingLearner], "--command", request), &preview); err != nil || preview.NextState.Revision != 1 || len(preview.NextState.Actors) != 1 || len(preview.NextState.Enrollments) != 1 {
		t.Fatal("invalid learner preview")
	}
	var snapshot world.TrainingState
	if err := json.Unmarshal(invoke(nil, "snapshot", "--state-dir", dir, "--credential", credentials[world.LedgerAuditor]), &snapshot); err != nil || snapshot.Revision != 0 || len(snapshot.Enrollments) != 0 {
		t.Fatal("preview or denial wrote training state")
	}
	var event world.TrainingEvent
	first := invoke(nil, "apply", "--state-dir", dir, "--credential", credentials[world.TrainingLearner], "--command", request)
	if err := json.Unmarshal(first, &event); err != nil || event.AfterSHA256 != preview.AfterSHA256 {
		t.Fatal("actual request differs from preview")
	}
	if retry := invoke(nil, "apply", "--state-dir", dir, "--credential", credentials[world.TrainingLearner], "--command", request); !bytes.Equal(first, retry) {
		t.Fatal("exact retry changed enrollment receipt")
	}
	approve := write("approve.json", world.TrainingCommand{ID: "cmd-approve", Action: world.TrainingApprove, ExpectedWorldRevision: 1, EnrollmentID: "enrollment-test", ExpectedEnrollmentRevision: 1})
	invoke(nil, "apply", "--state-dir", dir, "--credential", credentials[world.TrainingRegistrar], "--command", approve)
	if err := json.Unmarshal(invoke(nil, "verify", "--state-dir", dir, "--credential", credentials[world.LedgerAuditor]), &verification); err != nil || verification.Events != 2 {
		t.Fatal("training authoritative history did not verify")
	}
}
