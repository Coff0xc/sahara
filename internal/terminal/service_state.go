package terminal

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/persona"
)

const (
	serviceStatusFile = "/run/services.json"
	serviceLogFile    = "/var/log/services.log"
)

// HTTPServiceChange is an approved synthetic transition, never a visitor input
// or a host service operation. Revision 1 is the initial node snapshot.
type HTTPServiceChange struct {
	Revision    int
	EffectiveAt time.Time
	Running     bool
	Uncertain   bool
}

type serviceRecord struct {
	Name     string   `json:"name"`
	Config   []string `json:"config"`
	Running  bool     `json:"running"`
	PID      int      `json:"pid,omitempty"`
	Listener string   `json:"listener,omitempty"`
}

type serviceSnapshot struct {
	Revision int           `json:"revision"`
	SSH      serviceRecord `json:"ssh"`
	HTTP     serviceRecord `json:"http"`
	modified time.Time
	log      string
}

// Compile the bounded history before accepting connections. Late deliveries
// are ordered by revision. Replaying the same event does not add a log line.
func compileServices(scene persona.Persona, files map[string]string, boot, now time.Time, input []HTTPServiceChange) (serviceSnapshot, error) {
	var snapshot serviceSnapshot
	if len(input) > 32 || boot.After(now) {
		return snapshot, errors.New("invalid service history or clock")
	}
	for _, file := range []string{serviceStatusFile, serviceLogFile} {
		if _, reserved := files[file]; reserved {
			return snapshot, errors.New("service projection conflicts with a scenario artifact")
		}
	}
	snapshot.SSH = serviceRecord{"sshd", []string{"/etc/passwd", "/etc/group"}, true, 311, fmt.Sprintf("0.0.0.0:%d", scene.SSHPort)}
	snapshot.HTTP = serviceRecord{"nginx", []string{"/etc/nginx/nginx.conf", "/srv/app/config.json"}, true, 412, fmt.Sprintf("127.0.0.1:%d", scene.HTTPPort)}
	for _, service := range []serviceRecord{snapshot.SSH, snapshot.HTTP} {
		for _, file := range service.Config {
			if strings.TrimSpace(files[file]) == "" {
				return serviceSnapshot{}, fmt.Errorf("missing required service configuration: %s", file)
			}
		}
	}
	changes := slices.Clone(input)
	slices.SortFunc(changes, func(a, b HTTPServiceChange) int {
		return cmp.Compare(a.Revision, b.Revision)
	})
	last := HTTPServiceChange{Revision: 1, EffectiveAt: boot, Running: true}
	var log strings.Builder
	appendEvent := func(change HTTPServiceChange, service string) {
		quality := "node"
		if change.Uncertain {
			quality = "uncertain"
		}
		fmt.Fprintf(&log, "%s source=synthetic event=%s-%d running=%t clock=%s\n", change.EffectiveAt.UTC().Format(time.RFC3339Nano), service, change.Revision, change.Running, quality)
	}
	appendEvent(last, snapshot.SSH.Name)
	appendEvent(last, snapshot.HTTP.Name)
	for _, change := range changes {
		if change.Revision == last.Revision && change.EffectiveAt.Equal(last.EffectiveAt) && change.Running == last.Running && change.Uncertain == last.Uncertain {
			continue
		}
		if change.Revision != last.Revision+1 || change.EffectiveAt.Before(last.EffectiveAt) || change.EffectiveAt.After(now) || change.Running == last.Running {
			return serviceSnapshot{}, errors.New("inconsistent service transition")
		}
		appendEvent(change, snapshot.HTTP.Name)
		last = change
	}
	snapshot.Revision, snapshot.modified, snapshot.log = last.Revision, last.EffectiveAt, log.String()
	if !last.Running {
		snapshot.HTTP.Running, snapshot.HTTP.PID, snapshot.HTTP.Listener = false, 0, ""
	}
	return snapshot, nil
}

func (s serviceSnapshot) project(files map[string]string) {
	if s.Revision == 0 {
		return
	}
	data, _ := json.Marshal(s) // Fixed schema, no user-controlled fields.
	files[serviceStatusFile], files[serviceLogFile] = string(data)+"\n", s.log
}

func (s serviceSnapshot) display(command, pid string) CommandResult {
	if s.Revision == 0 {
		return CommandResult{Status: 1, Stderr: command + ": service state unavailable\n"}
	}
	var out strings.Builder
	if command == "ps" {
		out.WriteString("  PID TTY          TIME CMD\n    1 ?        00:00:01 systemd\n")
	} else {
		out.WriteString("State  Recv-Q Send-Q Local Address:Port Peer Address:Port\n")
	}
	for _, service := range []serviceRecord{s.SSH, s.HTTP} {
		if !service.Running {
			continue
		}
		if command == "ps" {
			fmt.Fprintf(&out, "%5d ?        00:00:00 %s\n", service.PID, service.Name)
		} else {
			fmt.Fprintf(&out, "LISTEN 0      128    %s     0.0.0.0:*\n", service.Listener)
		}
	}
	if command == "ps" {
		fmt.Fprintf(&out, "%5s pts/0    00:00:00 bash\n", pid)
	}
	return CommandResult{Stdout: out.String()}
}
