package world

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
)

func trainingFixture(t *testing.T) (*TrainingLedger, TrainingSpec, string, map[string]string) {
	t.Helper()
	clock := int64(1800000000)
	spec := TrainingSpec{Version: TrainingVersion, WorldID: "world-training", Site: "synthetic-training", Clock: clock,
		Courses: []TrainingCourseSpec{
			{ID: "course-a", Capacity: 1, Starts: clock + 3600, Ends: clock + 7200, InstructorID: "actor-instructor", AssessorID: "actor-assessor", PassPercent: 70, Modules: []TrainingModuleSpec{{ID: "module-first", MinMinutes: 5}, {ID: "module-second", MinMinutes: 10}}},
			{ID: "course-b", Capacity: 2, Starts: clock + 3600, Ends: clock + 7200, InstructorID: "actor-instructor", AssessorID: "actor-assessor", PassPercent: 60, Modules: []TrainingModuleSpec{{ID: "module-b", MinMinutes: 5}}},
		}}
	tokens := map[string]string{}
	for i, role := range trainingRoles() {
		id := "actor-" + string(role)
		spec.Actors = append(spec.Actors, LedgerActorSpec{ID: id, Role: role})
		tokens[id] = base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{byte(i + 1)}, 32))
	}
	for i, role := range []struct {
		id   string
		role LedgerRole
	}{{"learner-two", TrainingLearner}, {"learner-three", TrainingLearner}, {"learner-four", TrainingLearner}, {"instructor-other", TrainingInstructor}, {"assessor-other", TrainingAssessor}} {
		id := "actor-" + role.id
		spec.Actors = append(spec.Actors, LedgerActorSpec{ID: id, Role: role.role})
		tokens[id] = base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{byte(i + 30)}, 32))
	}
	dir, err := privatefile.MkdirTemp(t.TempDir(), "training-")
	if err != nil {
		t.Fatal(err)
	}
	ledger, err := CreateTraining(t.Context(), dir, spec, tokens)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ledger.Close() })
	return ledger, spec, dir, tokens
}

func TestTrainingWaitlistProgressAssessmentAndExpiry(t *testing.T) {
	ledger, spec, dir, tokens := trainingFixture(t)
	ctx := t.Context()
	auditor := credential(tokens, "auditor")
	snapshot := func() TrainingState {
		t.Helper()
		s, err := ledger.Snapshot(ctx, auditor)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	issue := func(role string, cmd TrainingCommand, want error) TrainingEvent {
		t.Helper()
		before := snapshot()
		cmd.ExpectedWorldRevision = before.Revision
		if i, found := before.enrollmentIndex(cmd.EnrollmentID); found {
			cmd.ExpectedEnrollmentRevision = before.Enrollments[i].Revision
		}
		event, err := ledger.Apply(ctx, credential(tokens, role), cmd)
		if !errors.Is(err, want) {
			t.Fatalf("%s: got %v want %v", cmd.ID, err, want)
		}
		after := snapshot()
		if want != nil {
			if !reflect.DeepEqual(before, after) {
				t.Fatal("denial mutated course or enrollment")
			}
		} else if event.Sequence != before.Revision+1 || event.BeforeSHA256 != ledgerDigest(before) || event.AfterSHA256 != ledgerDigest(after) {
			t.Fatal("receipt did not bind the authoritative transition")
		}
		return event
	}
	request := func(learner, id, course string) {
		issue(learner, TrainingCommand{ID: "cmd-request-" + id, Action: TrainingRequest, EnrollmentID: "enrollment-" + id, CourseID: course}, nil)
	}
	step := func(role, id, enroll string, action TrainingAction, want error) {
		issue(role, TrainingCommand{ID: "cmd-" + id, Action: action, EnrollmentID: "enrollment-" + enroll}, want)
	}
	advance := func(id string, clock int64) {
		issue("scheduler", TrainingCommand{ID: "cmd-" + id, Action: TrainingAdvance, AdvanceTo: clock}, nil)
	}
	get := func(id string) TrainingEnrollment {
		s := snapshot()
		i, found := s.enrollmentIndex("enrollment-" + id)
		if !found {
			t.Fatal("missing enrollment")
		}
		return s.Enrollments[i]
	}
	for _, entry := range []struct{ learner, id string }{{"learner", "first"}, {"learner-two", "second"}, {"learner-three", "third"}} {
		request(entry.learner, entry.id, "course-a")
		step("registrar", "approve-"+entry.id, entry.id, TrainingApprove, nil)
	}
	if got := snapshot().Courses[0]; got.ReservedSeats != 1 || got.WaitlistedSeats != 2 {
		t.Fatal("course seat and queue capacity incorrect")
	}
	step("learner-two", "foreign-withdraw", "first", TrainingWithdraw, ErrLedgerPermission)
	step("learner", "withdraw-first", "first", TrainingWithdraw, nil)
	step("registrar", "skip-waitlist", "third", TrainingPromote, ErrLedgerConflict)
	request("learner-four", "fourth", "course-a")
	step("registrar", "approve-fourth", "fourth", TrainingApprove, nil)
	if got := get("fourth"); got.Status != TrainingWaitlisted || got.AdmittedRevision != 0 {
		t.Fatal("later approval jumped waitlist")
	}
	step("registrar", "promote-oldest", "second", TrainingPromote, nil)
	if got := get("second"); got.Status != TrainingEnrolled || got.AdmittedRevision <= got.ApprovedRevision {
		t.Fatal("FIFO promotion did not reserve seat")
	}
	issue("administrator", TrainingCommand{ID: "cmd-revoke-third", Action: TrainingRevoke, TargetActor: "actor-learner-three"}, nil)
	if get("third").Status != TrainingWithdrawn || snapshot().Courses[0].WaitlistedSeats != 1 {
		t.Fatal("revocation did not release waiting entry")
	}
	request("learner", "fail-b", "course-b")
	step("registrar", "approve-fail-b", "fail-b", TrainingApprove, nil)
	request("learner-four", "expire-b", "course-b")
	step("registrar", "approve-expire-b", "expire-b", TrainingApprove, nil)
	request("learner-two", "unconfirmed-b", "course-b")
	step("learner-two", "premature-start", "second", TrainingStartLearning, ErrLedgerRule)
	start := spec.Courses[0].Starts
	advance("training-start", start)
	if get("fourth").Status != TrainingExpired || get("unconfirmed-b").Status != TrainingExpired || snapshot().Courses[0].WaitlistedSeats != 0 {
		t.Fatal("open request or waitlist did not expire at cohort start")
	}
	step("learner-two", "start-second", "second", TrainingStartLearning, nil)
	step("learner", "start-fail-b", "fail-b", TrainingStartLearning, nil)
	issue("instructor", TrainingCommand{ID: "cmd-too-early", Action: TrainingRecordProgress, EnrollmentID: "enrollment-second", ModuleID: "module-first"}, ErrLedgerRule)
	advance("first-module-elapsed", start+300)
	issue("instructor", TrainingCommand{ID: "cmd-skip-module", Action: TrainingRecordProgress, EnrollmentID: "enrollment-second", ModuleID: "module-second"}, ErrLedgerRule)
	issue("instructor-other", TrainingCommand{ID: "cmd-wrong-instructor", Action: TrainingRecordProgress, EnrollmentID: "enrollment-second", ModuleID: "module-first"}, ErrLedgerPermission)
	issue("learner-two", TrainingCommand{ID: "cmd-self-credit", Action: TrainingRecordProgress, EnrollmentID: "enrollment-second", ModuleID: "module-first"}, ErrLedgerPermission)
	issue("instructor", TrainingCommand{ID: "cmd-first-module", Action: TrainingRecordProgress, EnrollmentID: "enrollment-second", ModuleID: "module-first"}, nil)
	step("learner-two", "premature-assessment", "second", TrainingSubmitAssessment, ErrLedgerRule)
	issue("instructor", TrainingCommand{ID: "cmd-module-b", Action: TrainingRecordProgress, EnrollmentID: "enrollment-fail-b", ModuleID: "module-b"}, nil)
	step("learner", "submit-fail", "fail-b", TrainingSubmitAssessment, nil)
	issue("instructor", TrainingCommand{ID: "cmd-self-grade", Action: TrainingAssess, EnrollmentID: "enrollment-fail-b", ScorePercent: 100}, ErrLedgerPermission)
	issue("assessor-other", TrainingCommand{ID: "cmd-wrong-assessor", Action: TrainingAssess, EnrollmentID: "enrollment-fail-b", ScorePercent: 100}, ErrLedgerPermission)
	zero := TrainingCommand{ID: "cmd-zero-score", Action: TrainingAssess, EnrollmentID: "enrollment-fail-b", ScorePercent: 0}
	zeroEvent := issue("assessor", zero, nil)
	if got := get("fail-b"); got.Status != TrainingFailed || got.Assessment == nil || got.Assessment.ScorePercent != 0 || snapshot().Courses[1].FailedLearners != 1 {
		t.Fatal("zero assessment was lost or marked complete")
	}
	// The score is required on the wire, and zero must survive marshaling,
	// persisted canonical event decoding, replay and state verification.
	raw := ledgerJSON(zeroEvent.Command)
	if !bytes.Contains(raw, []byte(`"score_percent":0`)) {
		t.Fatalf("explicit zero absent: %s", raw)
	}
	decoded, err := DecodeTrainingCommand(raw)
	if err != nil || decoded != zeroEvent.Command {
		t.Fatal("zero grade wire roundtrip", err)
	}
	issue("instructor", TrainingCommand{ID: "cmd-earlier-second", Action: TrainingRecordProgress, EnrollmentID: "enrollment-second", ModuleID: "module-second"}, ErrLedgerRule)
	advance("second-module-elapsed", start+900)
	issue("instructor", TrainingCommand{ID: "cmd-second-module", Action: TrainingRecordProgress, EnrollmentID: "enrollment-second", ModuleID: "module-second"}, nil)
	step("learner-two", "submit-complete", "second", TrainingSubmitAssessment, nil)
	issue("assessor", TrainingCommand{ID: "cmd-pass", Action: TrainingAssess, EnrollmentID: "enrollment-second", ScorePercent: 85}, nil)
	if got := get("second"); got.Status != TrainingCompleted || got.Assessment.ScorePercent != 85 || snapshot().Courses[0].CompletedLearners != 1 || snapshot().Courses[0].ReservedSeats != 0 {
		t.Fatal("independent pass did not release capacity or store score")
	}
	advance("course-end", spec.Courses[1].Ends)
	if get("expire-b").Status != TrainingExpired || snapshot().Courses[1].ReservedSeats != 0 {
		t.Fatal("unused seat did not expire and release at course end")
	}
	if retry, err := ledger.Apply(ctx, credential(tokens, "assessor"), zeroEvent.Command); err != nil || !reflect.DeepEqual(retry, zeroEvent) {
		t.Fatal("exact zero-score receipt retry differs", err)
	}
	final := snapshot()
	verified, err := ledger.Verify(ctx, auditor)
	if err != nil || verified.Events != final.Revision || verified.StateSHA256 != ledgerDigest(final) {
		t.Fatalf("independent history failed %+v %v", verified, err)
	}
	normal, _, _ := initializeTraining(spec)
	corrupted := final
	corrupted.Courses = append([]TrainingCourse(nil), final.Courses...)
	corrupted.Courses[0].CompletedLearners++
	if err := validateTrainingState(normal, corrupted); !errors.Is(err, ErrLedgerIntegrity) {
		t.Fatal("course count corruption accepted")
	}
	if err := ledger.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenTraining(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if got, err := reopened.Snapshot(ctx, auditor); err != nil || !reflect.DeepEqual(got, final) {
		t.Fatal("reopened course state differs", err)
	}
	if got, err := reopened.Verify(ctx, auditor); err != nil || got != verified {
		t.Fatal("reopened course verification differs", err)
	}
	var eventRaw []byte
	if err := reopened.db.QueryRowContext(ctx, "SELECT event FROM ledger_events WHERE seq=2").Scan(&eventRaw); err != nil {
		t.Fatal(err)
	}
	var altered TrainingEvent
	if json.Unmarshal(eventRaw, &altered) != nil {
		t.Fatal("read actual event")
	}
	altered.ObservedAt++
	altered.SHA256 = altered.digest()
	if _, err := reopened.db.ExecContext(ctx, "UPDATE ledger_events SET event=? WHERE seq=2", ledgerJSON(altered)); err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.Verify(ctx, auditor); !errors.Is(err, ErrLedgerIntegrity) {
		t.Fatal("altered early receipt escaped replay", err)
	}
}

func TestTrainingConcurrentAdmissionAndExactReplay(t *testing.T) {
	ledger, _, dir, tokens := trainingFixture(t)
	ctx := t.Context()
	for i, role := range []string{"learner", "learner-two"} {
		id := []string{"a", "b"}[i]
		if _, err := ledger.Apply(ctx, credential(tokens, role), TrainingCommand{ID: "cmd-request-" + id, Action: TrainingRequest, ExpectedWorldRevision: int64(i), EnrollmentID: "enrollment-" + id, CourseID: "course-a"}); err != nil {
			t.Fatal(err)
		}
	}
	other, err := OpenTraining(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	type result struct {
		event   TrainingEvent
		command TrainingCommand
		err     error
	}
	results := make(chan result, 2)
	var wg sync.WaitGroup
	for i, client := range []*TrainingLedger{ledger, other} {
		wg.Add(1)
		go func(i int, client *TrainingLedger) {
			defer wg.Done()
			id := []string{"a", "b"}[i]
			cmd := TrainingCommand{ID: "cmd-approve-" + id, Action: TrainingApprove, ExpectedWorldRevision: 2, EnrollmentID: "enrollment-" + id, ExpectedEnrollmentRevision: 1}
			event, err := client.Apply(ctx, credential(tokens, "registrar"), cmd)
			results <- result{event, cmd, err}
		}(i, client)
	}
	wg.Wait()
	close(results)
	var winner, loser result
	for got := range results {
		if got.err == nil {
			winner = got
		} else if errors.Is(got.err, ErrLedgerConflict) {
			loser = got
		} else {
			t.Fatal(got.err)
		}
	}
	if winner.event.Sequence != 3 || loser.command.ID == "" {
		t.Fatal("expected one concurrent admission and one version denial")
	}
	loser.command.ExpectedWorldRevision = 3
	if _, err := other.Apply(ctx, credential(tokens, "registrar"), loser.command); err != nil {
		t.Fatal("losing approval could not join waitlist", err)
	}
	if event, err := ledger.Apply(ctx, credential(tokens, "registrar"), winner.command); err != nil || !reflect.DeepEqual(event, winner.event) {
		t.Fatal("exact admission retry changed receipt", err)
	}
	state, err := other.Snapshot(ctx, credential(tokens, "auditor"))
	if err != nil || state.Revision != 4 || state.Courses[0].ReservedSeats != 1 || state.Courses[0].WaitlistedSeats != 1 {
		t.Fatal("concurrent admissions oversubscribed course")
	}
	if got, err := ledger.Verify(ctx, credential(tokens, "auditor")); err != nil || got.Events != 4 {
		t.Fatal("concurrent state replay failed", err)
	}
}

func TestTrainingActualHTTPRoleProjectionAndWireBoundary(t *testing.T) {
	ledger, spec, _, tokens := trainingFixture(t)
	ctx := t.Context()
	apply := func(role string, cmd TrainingCommand) {
		t.Helper()
		state, err := ledger.Snapshot(ctx, credential(tokens, "auditor"))
		if err != nil {
			t.Fatal(err)
		}
		cmd.ExpectedWorldRevision = state.Revision
		if i, ok := state.enrollmentIndex(cmd.EnrollmentID); ok {
			cmd.ExpectedEnrollmentRevision = state.Enrollments[i].Revision
		}
		if _, err := ledger.Apply(ctx, credential(tokens, role), cmd); err != nil {
			t.Fatal(err)
		}
	}
	apply("learner", TrainingCommand{ID: "cmd-private-record", Action: TrainingRequest, EnrollmentID: "enrollment-private", CourseID: "course-b"})
	apply("registrar", TrainingCommand{ID: "cmd-private-approve", Action: TrainingApprove, EnrollmentID: "enrollment-private"})
	apply("scheduler", TrainingCommand{ID: "cmd-start-time", Action: TrainingAdvance, AdvanceTo: spec.Courses[1].Starts})
	apply("learner", TrainingCommand{ID: "cmd-private-start", Action: TrainingStartLearning, EnrollmentID: "enrollment-private"})
	apply("scheduler", TrainingCommand{ID: "cmd-learning-time", Action: TrainingAdvance, AdvanceTo: spec.Courses[1].Starts + 300})
	apply("instructor", TrainingCommand{ID: "cmd-private-progress", Action: TrainingRecordProgress, EnrollmentID: "enrollment-private", ModuleID: "module-b"})
	apply("learner", TrainingCommand{ID: "cmd-private-submit", Action: TrainingSubmitAssessment, EnrollmentID: "enrollment-private"})
	// This last assessment is executed by a real normal HTTP client.
	server, err := ListenTrainingHTTP(ledger, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	serviceCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- server.Serve(serviceCtx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	clients := []*http.Client{{Transport: &http.Transport{}, Timeout: 3 * time.Second}, {Transport: &http.Transport{}, Timeout: 3 * time.Second}}
	for _, client := range clients {
		t.Cleanup(client.CloseIdleConnections)
	}
	call := func(client *http.Client, role, path string, body []byte, want int, out any) []byte {
		t.Helper()
		method := http.MethodGet
		if body != nil {
			method = http.MethodPost
		}
		r, err := http.NewRequestWithContext(serviceCtx, method, "http://"+server.Address()+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if role != "" {
			r.Header.Set("X-World-Actor", "actor-"+role)
			r.Header.Set("Authorization", "Bearer "+tokens["actor-"+role])
		}
		if body != nil {
			r.Header.Set("Content-Type", "application/json")
		}
		resp, err := client.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != want {
			t.Fatalf("HTTP %s expected %d got %d: %s", path, want, resp.StatusCode, raw)
		}
		for _, token := range tokens {
			if bytes.Contains(raw, []byte(token)) {
				t.Fatal("credential leaked")
			}
		}
		if out != nil && json.Unmarshal(raw, out) != nil {
			t.Fatal("invalid response")
		}
		return raw
	}
	var state TrainingState
	call(clients[0], "auditor", "/v1/snapshot", nil, http.StatusOK, &state)
	cmd := TrainingCommand{ID: "cmd-zero", Action: TrainingAssess, ExpectedWorldRevision: state.Revision, EnrollmentID: "enrollment-private", ExpectedEnrollmentRevision: state.Enrollments[0].Revision, ScorePercent: 0}
	raw := ledgerJSON(cmd)
	for _, bad := range [][]byte{bytes.Replace(raw, []byte(`,"score_percent":0`), nil, 1), bytes.Replace(raw, []byte(`"score_percent":0`), []byte(`"score_percent":null`), 1), append(bytes.Clone(raw[:len(raw)-1]), []byte(`,"course_id":""}`)...)} {
		call(clients[0], "assessor", "/v1/apply", bad, http.StatusBadRequest, nil)
	}
	call(clients[0], "learner", "/v1/apply", raw, http.StatusForbidden, nil)
	var preview TrainingPreview
	call(clients[0], "assessor", "/v1/preview", raw, http.StatusOK, &preview)
	if preview.NextState.Enrollments[0].Assessment.ScorePercent != 0 || preview.NextState.Courses[1].FailedLearners != 1 {
		t.Fatal("assessment preview incorrectly imputed zero")
	}
	var before TrainingState
	call(clients[1], "auditor", "/v1/snapshot", nil, http.StatusOK, &before)
	if !reflect.DeepEqual(state, before) {
		t.Fatal("preview changed authority")
	}
	var event, retry TrainingEvent
	call(clients[0], "assessor", "/v1/apply", raw, http.StatusOK, &event)
	call(clients[1], "assessor", "/v1/apply", raw, http.StatusOK, &retry)
	if event.AfterSHA256 != preview.AfterSHA256 || !reflect.DeepEqual(event, retry) {
		t.Fatal("assessment replay or preview differs")
	}
	var other, owner, full TrainingState
	otherRaw := call(clients[1], "learner-two", "/v1/snapshot", nil, http.StatusOK, &other)
	call(clients[0], "learner", "/v1/snapshot", nil, http.StatusOK, &owner)
	call(clients[1], "auditor", "/v1/snapshot", nil, http.StatusOK, &full)
	if len(other.Actors) != 1 || other.Actors[0].ID != "actor-learner-two" || len(other.Enrollments) != 0 || other.Courses[1].FailedLearners != 0 || bytes.Contains(otherRaw, []byte("enrollment-private")) || len(owner.Enrollments) != 1 || owner.Enrollments[0].Assessment.ScorePercent != 0 || owner.Courses[1].FailedLearners != 0 || full.Courses[1].FailedLearners != 1 {
		t.Fatal("learner view leaked unrelated assessment or suppressed own grade")
	}
	for i, id := range []string{"enrollment-private", "enrollment-nonexistent"} {
		foreign := TrainingCommand{ID: []string{"cmd-foreign", "cmd-unknown"}[i], Action: TrainingWithdraw, ExpectedWorldRevision: full.Revision, EnrollmentID: id, ExpectedEnrollmentRevision: 1}
		call(clients[1], "learner-two", "/v1/preview", ledgerJSON(foreign), http.StatusForbidden, nil)
		call(clients[1], "learner-two", "/v1/apply", ledgerJSON(foreign), http.StatusForbidden, nil)
	}
	call(clients[0], "learner", "/v1/history", nil, http.StatusForbidden, nil)
	var verified LedgerVerification
	call(clients[1], "auditor", "/v1/verify", nil, http.StatusOK, &verified)
	if verified.StateSHA256 != event.AfterSHA256 || verified.Events != full.Revision {
		t.Fatal("privacy view affected full authoritative history")
	}
}
