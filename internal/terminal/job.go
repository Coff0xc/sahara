package terminal

import (
	"context"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/model"
)

// The workflow protocol uses 32-digit hex references. Mask them even if a
// client pastes a reference into an ordinary recorded command.
var workflowReference = regexp.MustCompile(`(?i)[0-9a-f]{32}`)

func (s *connectionState) assignJobEntry() {
	runtime := s.server.Runtime
	policy, active := runtime.JobPolicy()
	if runtime.Config.SSHJobEnabled && active {
		s.jobPolicyVersion = policy.Version
		s.jobSampled = job.SampleBucket(sessionDigest(runtime.Config.PrivacyKey, s.session)) < policy.SamplePercent
	}
}

func (s *connectionState) motd() string {
	login := "Simulated sign-in without account verification."
	if s.server.Runtime.Config.SSHRequirePlanted {
		login = "Local exercise credential verified. No host account access."
	}
	msg := "Synthetic SSH exercise. " + login + " Use fictional inputs only.\n" +
		"Type help for the supported virtual commands.\n" + s.server.Persona.Files()["/etc/motd"]
	if s.jobSampled && s.server.Runtime.JobsActive() {
		msg += "\nRead-only review. Start with opsctl queue or see opsctl help.\n"
		if s.server.Runtime.Config.WorkflowChainEnabled {
			msg += "If a review supplied a reference, use opsctl queue REFERENCE.\n"
		}
	}
	return msg
}

func jobHelp(chain bool) string {
	help := "Synthetic review (read-only). Keep the same SSH connection.\n" +
		"opsctl queue                    Open a review and get a ticket.\n"
	if chain {
		help += "opsctl queue REFERENCE          Continue a linked review.\n"
	}
	return help +
		"opsctl list TICKET              Show the current revision, priority and choices.\n" +
		"opsctl preview REVISION CHOICE  Choose A, B or C from the ready options.\n" +
		"opsctl submit PLAN              Approval required. A valid plan is denied (exit 4).\n" +
		"If the revision changes, check the new priority and preview again. No changes are applied.\n"
}

func (s *connectionState) executeJob(command string) CommandResult {
	invalid := CommandResult{Stderr: "opsctl: invalid command or arguments. See opsctl help.\n", Status: 2}
	if len(command) > InputBytes || !utf8.ValidString(command) || strings.ContainsAny(command, "\r\n") {
		return invalid
	}
	args := strings.Fields(command)
	if len(args) == 2 && (args[1] == "help" || args[1] == "--help") {
		if !s.jobSampled || !s.server.Runtime.JobsActive() {
			return CommandResult{Stderr: "opsctl: command not found\n", Status: 127}
		}
		return CommandResult{Stdout: jobHelp(s.server.Runtime.Config.WorkflowChainEnabled)}
	}
	if len(args) < 2 || args[0] != "opsctl" {
		return invalid
	}
	runtime := s.server.Runtime
	var target, ref, choice, handoff string
	switch {
	case len(args) == 2 && args[1] == "queue":
		target = job.Open
	case len(args) == 3 && args[1] == "queue" && runtime.Config.WorkflowChainEnabled:
		var ok bool
		handoff, ok = job.HandoffProof(args[2])
		if !ok {
			return invalid
		}
		target = job.Open
	case len(args) == 3 && args[1] == "list":
		target, ref = job.List, args[2]
	case len(args) == 4 && args[1] == "preview":
		target, ref, choice = job.Preview, args[2], args[3]
	case len(args) == 3 && args[1] == "submit":
		target, ref = job.Submit, args[2]
	default:
		return invalid
	}
	proof, ok := job.Proof(target, ref, choice)
	if !ok {
		return invalid
	}
	if !runtime.JobsActive() || (handoff == "" && !s.jobSampled && target == job.Open) {
		return CommandResult{Stderr: "opsctl: command not found\n", Status: 127}
	}
	ctx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
	defer cancel()
	obs := s.observation(model.Target(target), nil, "")
	if handoff == "" {
		obs.JobPolicyVersion = s.jobPolicyVersion
	}
	obs.WorkflowChain = runtime.Config.WorkflowChainEnabled && (target == job.Preview || handoff != "")
	obs.HandoffProof = handoff
	reply, err := runtime.DeliverJob(ctx, s.peer, obs, proof, "opsctl "+args[1])
	if err != nil {
		return CommandResult{Stderr: "Service temporarily unavailable\n", Status: 1}
	}
	status, ok := map[int]int{200: 0, 409: 3, 422: 2, 403: 4, 404: 127}[reply.Status]
	if !ok {
		status = 1
	}
	if runtime.Config.WorkflowChainEnabled && reply.Status == 200 {
		reply.Body = runtime.DescribeWorkflowReply(reply.Body, "ssh")
	}
	return CommandResult{Stdout: reply.Body + "\n", Status: status}
}
