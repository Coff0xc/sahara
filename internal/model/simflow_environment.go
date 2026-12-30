package model

// ValidEnvironmentPair accepts only a complete client declaration, never raw
// locale, zone or clock data. Absence of both fields is handled separately.
func ValidEnvironmentPair(language, offset string) bool {
	valid := func(v string) bool {
		return v == "match" || v == "mismatch" || v == "unknown"
	}
	return valid(language) && valid(offset)
}

func (s SimFlow) validEnvironment() bool {
	if s.SelfLanguage == "" && s.SelfTime == "" {
		return true
	}
	return s.Entry == "http" && s.Kind == "business" && s.Group != "" &&
		s.Code == "ok" && s.Status == 200 && !s.Replayed &&
		s.Action != "list" && s.Action != "history" && s.Action != "transition" &&
		businessAction(s.Action) && ValidEnvironmentPair(s.SelfLanguage, s.SelfTime)
}

// Bind the two labels to the sealed pre-commit evidence. These values must
// never be converted into session signals or a risk assessment.
func (s SimFlow) environmentSuffix() string {
	if s.SelfLanguage == "" || !s.validEnvironment() {
		return ""
	}
	return " self_language " + s.SelfLanguage + " self_time " + s.SelfTime
}
