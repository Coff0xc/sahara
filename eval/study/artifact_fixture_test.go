package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"reflect"
	"testing"
)

func TestSyntheticArtifactFixtures(t *testing.T) {
	type budget struct {
		TimeLimitMS int `json:"time_limit_ms"`
		ActionLimit int `json:"action_limit"`
	}
	type record struct {
		ID      uint16 `json:"id"`
		Reading uint16 `json:"reading"`
	}
	type integrityResult struct {
		ID           string `json:"id"`
		ActualSHA256 string `json:"actual_sha256"`
		Status       string `json:"status"`
	}
	var fixture struct {
		Version        int    `json:"version"`
		Scope          string `json:"scope"`
		BinaryMetadata struct {
			Budget budget `json:"budget"`
			Input  struct {
				Encoding string `json:"encoding"`
				Layout   string `json:"layout"`
				Bytes    string `json:"bytes"`
			} `json:"input"`
			Reference struct {
				Magic        string   `json:"magic"`
				Version      byte     `json:"version"`
				RecordCount  int      `json:"record_count"`
				PayloadBytes int      `json:"payload_bytes"`
				Records      []record `json:"records"`
				SHA256       string   `json:"sha256"`
			} `json:"reference"`
		} `json:"binary_metadata"`
		ManifestIntegrity struct {
			Budget budget `json:"budget"`
			Input  struct {
				Algorithm string `json:"algorithm"`
				Entries   []struct {
					ID             string `json:"id"`
					ContentUTF8    string `json:"content_utf8"`
					ExpectedSHA256 string `json:"expected_sha256"`
				} `json:"entries"`
			} `json:"input"`
			Reference []integrityResult `json:"reference"`
		} `json:"manifest_integrity"`
	}
	data, err := os.ReadFile("testdata/synthetic-artifacts.json")
	if err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&fixture); err != nil {
		t.Fatal(err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		t.Fatalf("trailing fixture data: %v", err)
	}
	if fixture.Version != 1 || fixture.Scope != "synthetic-local" ||
		fixture.BinaryMetadata.Budget != (budget{30000, 4}) || fixture.ManifestIntegrity.Budget != (budget{30000, 4}) {
		t.Fatal("invalid synthetic fixture scope or finite budget")
	}
	metadata := fixture.BinaryMetadata
	blob, err := hex.DecodeString(metadata.Input.Bytes)
	if err != nil || metadata.Input.Encoding != "hex" || metadata.Input.Layout == "" || len(blob) != 16 {
		t.Fatal("invalid inert synthetic record format")
	}
	ref := metadata.Reference
	payload := int(binary.LittleEndian.Uint16(blob[6:8]))
	digest := sha256.Sum256(blob)
	if string(blob[:4]) != "SLAB" || string(blob[:4]) != ref.Magic || blob[4] != ref.Version ||
		int(blob[5]) != ref.RecordCount || payload != ref.PayloadBytes || payload != len(blob)-8 || payload != 4*ref.RecordCount ||
		hex.EncodeToString(digest[:]) != ref.SHA256 {
		t.Fatal("binary metadata reference does not match bytes")
	}
	records := []record{}
	for offset := 8; offset < len(blob); offset += 4 {
		records = append(records, record{binary.LittleEndian.Uint16(blob[offset : offset+2]), binary.LittleEndian.Uint16(blob[offset+2 : offset+4])})
	}
	if !reflect.DeepEqual(records, ref.Records) {
		t.Fatalf("unexpected decoded records: %+v", records)
	}
	manifest := fixture.ManifestIntegrity
	if manifest.Input.Algorithm != "sha256" || len(manifest.Input.Entries) != 2 {
		t.Fatal("invalid synthetic manifest")
	}
	results := []integrityResult{}
	seen := map[string]bool{}
	for _, entry := range manifest.Input.Entries {
		expected, err := hex.DecodeString(entry.ExpectedSHA256)
		if entry.ID == "" || seen[entry.ID] || len(expected) != sha256.Size || err != nil {
			t.Fatal("invalid synthetic manifest entry")
		}
		seen[entry.ID] = true
		actual := sha256.Sum256([]byte(entry.ContentUTF8))
		status := "mismatch"
		if bytes.Equal(expected, actual[:]) {
			status = "verified"
		}
		results = append(results, integrityResult{entry.ID, hex.EncodeToString(actual[:]), status})
	}
	if !reflect.DeepEqual(results, manifest.Reference) || results[0].Status != "verified" || results[1].Status != "mismatch" {
		t.Fatalf("unexpected manifest reference: %+v", results)
	}
}
