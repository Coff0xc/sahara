package terminal

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/model"
)

func (s *connectionState) motd() string {
	msg := s.server.Persona.Files()["/etc/motd"]
	if s.server.Runtime.Config.SSHJobEnabled && s.server.Runtime.JobsActive() {
		msg += "\nReplica maintenance queue: opsctl queue (preview only)\n"
	}
	return msg
}

func (s *connectionState) executeJob(command string) CommandResult {
	invalid := CommandResult{Stderr: "Usage: opsctl queue | list TICKET | preview REVISION CHOICE | submit PLAN\n", Status: 2}
	if len(command) > InputBytes || !utf8.ValidString(command) || strings.ContainsAny(command, "\r\n") {
		return invalid
	}
	args := strings.Fields(command)
	if len(args) < 2 || args[0] != "opsctl" {
		return invalid
	}
	var target, ref, choice string
	switch {
	case len(args) == 2 && args[1] == "queue":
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
	runtime := s.server.Runtime
	if !runtime.JobsActive() {
		return CommandResult{Stderr: "opsctl: command not found\n", Status: 127}
	}
	ctx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
	defer cancel()
	reply, err := runtime.DeliverJob(ctx, s.peer, s.observation(model.Target(target), nil, ""), proof, command)
	if err != nil {
		return CommandResult{Stderr: "Service temporarily unavailable\n", Status: 1}
	}
	status, ok := map[int]int{200: 0, 409: 3, 422: 2, 403: 4, 404: 127}[reply.Status]
	if !ok {
		status = 1
	}
	return CommandResult{Stdout: reply.Body + "\n", Status: status}
}
