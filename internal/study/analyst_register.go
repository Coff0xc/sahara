package study

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
)

const (
	allocationHeader = "commit,locale,slot,participant,first_file,second_file"
	consentHeader    = "commit,locale,slot,participant,consent_recorded,independent_human_verified"
	maxRegisterBytes = 4 << 20
)

// AnalystRegister binds opaque participant IDs to the organizer's private
// roster. The organizer is responsible for verifying consent and identity.
type AnalystRegister struct {
	build, digest string
	seats         map[string]*analystSeat
}

type analystSeat struct {
	locale                         string
	slot                           int
	recorded, consent, independent bool
}

// AllocationSHA256 binds a previously approved allocation to the exact CSV bytes.
func (r *AnalystRegister) AllocationSHA256() string { return r.digest }

// AnalystEnrollment exposes only aggregate checks. A verified participant
// belongs to exactly one of NoResponse, Incomplete and CompletePairs.
type AnalystEnrollment struct {
	Build            string                      `json:"build"`
	AllocationSHA256 string                      `json:"allocation_sha256"`
	ByLocale         map[string]*AnalystCoverage `json:"by_locale"`
}

type AnalystCoverage struct {
	Allocated            int `json:"allocated"`
	MissingConsentRecord int `json:"missing_consent_record"`
	ConsentDeclined      int `json:"consent_declined_or_withdrawn"`
	Unverified           int `json:"independent_human_unverified"`
	Verified             int `json:"verified"`
	NoResponse           int `json:"verified_without_response"`
	Incomplete           int `json:"verified_incomplete_pairs"`
	CompletePairs        int `json:"verified_complete_pairs"`
	ExcludedRows         int `json:"unverified_rows_excluded"`
}

// ReadAnalystRegister accepts the original two-packet allocation.csv and a
// separate organizer attestation. A header-only attestation means nobody has
// been verified yet. A missing or empty allocation cannot define a study.
func ReadAnalystRegister(build string, allocation, consent io.Reader) (*AnalystRegister, error) {
	if !buildPattern.MatchString(build) || allocation == nil || consent == nil {
		return nil, errors.New("expected candidate SHA, analyst allocation and consent records")
	}
	r := &AnalystRegister{build: build, seats: make(map[string]*analystSeat)}
	slots := make(map[string]bool)
	digest, err := readAnalystCSV(allocation, allocationHeader, func(row []string) bool {
		locale, who := row[1], row[3]
		slot, err := strconv.Atoi(row[2])
		if err != nil || row[0] != build || strconv.Itoa(slot) != row[2] {
			return false
		}
		if _, err := AllocateAnalyst(who, locale, slot, 1); err != nil {
			return false
		}
		prefix := fmt.Sprintf("%s/%02d-", locale, slot)
		if slots[prefix] || r.seats[who] != nil || row[4] != prefix+"1.html" || row[5] != prefix+"2.html" {
			return false
		}
		slots[prefix] = true
		r.seats[who] = &analystSeat{locale: locale, slot: slot}
		return true
	})
	if err != nil {
		return nil, fmt.Errorf("analyst allocation: %w", err)
	}
	if len(r.seats) == 0 {
		return nil, errors.New("analyst allocation has no seats")
	}
	r.digest = digest
	_, err = readAnalystCSV(consent, consentHeader, func(row []string) bool {
		seat := r.seats[row[3]]
		if seat == nil || seat.recorded || row[0] != build || row[1] != seat.locale || row[2] != strconv.Itoa(seat.slot) ||
			(row[4] != "true" && row[4] != "false") || (row[5] != "true" && row[5] != "false") {
			return false
		}
		seat.recorded, seat.consent, seat.independent = true, row[4] == "true", row[5] == "true"
		return true
	})
	if err != nil {
		return nil, fmt.Errorf("analyst consent: %w", err)
	}
	return r, nil
}

func readAnalystCSV(source io.Reader, header string, accept func([]string) bool) (string, error) {
	raw, err := io.ReadAll(io.LimitReader(source, maxRegisterBytes+1))
	if err != nil || len(raw) > maxRegisterBytes {
		return "", errors.New("unreadable or oversized register")
	}
	reader := csv.NewReader(bytes.NewReader(raw))
	fields, err := reader.Read()
	if err != nil || !slices.Equal(fields, strings.Split(header, ",")) {
		return "", errors.New("invalid register header")
	}
	for number := 2; ; number++ {
		row, err := reader.Read()
		if err == io.EOF {
			break
		}
		// csv.Reader enforces the header field count on every record.
		if err != nil || !accept(row) {
			return "", fmt.Errorf("invalid, mismatched or duplicate record %d", number)
		}
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw)), nil
}

func ScoreRegisteredAnalysts(rows []AnalystResult, register *AnalystRegister, build string) (AnalystReport, error) {
	if register == nil || register.build != build || len(register.seats) == 0 {
		return AnalystReport{}, errors.New("analyst register missing or for a different candidate")
	}
	return scoreAnalysts(rows, register)
}

func (r *AnalystRegister) filter(pairs map[string][]AnalystResult) *AnalystEnrollment {
	result := &AnalystEnrollment{Build: r.build, AllocationSHA256: r.digest, ByLocale: map[string]*AnalystCoverage{"en": {}, "zh-CN": {}}}
	for who, seat := range r.seats {
		group := result.ByLocale[seat.locale]
		group.Allocated++
		count := len(pairs[who])
		switch {
		case !seat.recorded:
			group.MissingConsentRecord++
		case !seat.consent:
			group.ConsentDeclined++
		case !seat.independent:
			group.Unverified++
		default:
			group.Verified++
			switch count {
			case 0:
				group.NoResponse++
			case 1:
				group.Incomplete++
			case 2:
				group.CompletePairs++
			}
			continue
		}
		group.ExcludedRows += count
		delete(pairs, who)
	}
	return result
}
