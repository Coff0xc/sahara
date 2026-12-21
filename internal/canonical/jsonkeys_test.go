package canonical

import "testing"

func TestValidateUniqueJSONKeysAcceptsNestedDocuments(t *testing.T) {
	document := []byte(`{"outer":{"left":1,"right":[{"id":"one"},{"id":"two"}]},"other":true}`)
	if err := ValidateUniqueJSONKeys(document); err != nil {
		t.Fatalf("valid JSON was rejected: %v", err)
	}
}

func TestValidateUniqueJSONKeysRejectsAmbiguousObjects(t *testing.T) {
	for _, document := range []string{
		`{"action":"read","action":"use"}`,
		`{"outer":{"stage":"task_started","stage":"task_completed"}}`,
		`[{"arm":"control","arm":"treatment"}]`,
	} {
		if err := ValidateUniqueJSONKeys([]byte(document)); err == nil {
			t.Fatalf("duplicate JSON key was accepted in %s", document)
		}
	}
}

func TestValidateUniqueJSONKeysRejectsTrailingContent(t *testing.T) {
	if err := ValidateUniqueJSONKeys([]byte(`{"valid":true} {"second":true}`)); err == nil {
		t.Fatal("trailing JSON was accepted")
	}
}
