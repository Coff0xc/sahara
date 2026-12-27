package app

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/aidecoy"
	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/decoyjournal"
	"github.com/Coff0xc/sahara/internal/httpserver"
	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/scenario"
	"github.com/Coff0xc/sahara/internal/sensor"
	"github.com/Coff0xc/sahara/internal/terminal"
)

func runScenario(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("scenario requires synthesize, generate, preview or diff")
	}
	if args[0] == "synthesize" {
		return synthesizeScenario(args[1:], stdout, stderr)
	}
	if args[0] == "preview" || args[0] == "diff" {
		return inspectScenarioWorkflow(args, stdout, stderr)
	}
	if args[0] != "generate" {
		return errors.New("scenario requires synthesize, generate, preview or diff")
	}
	flags := flag.NewFlagSet("scenario generate", flag.ContinueOnError)
	flags.SetOutput(stderr)
	specPath := flags.String("spec", "", "scenario specification")
	output := flags.String("output", "", "new output directory")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 || *specPath == "" || *output == "" {
		return errors.New("--spec and --output are required")
	}
	spec, err := readScenarioSpec(*specPath)
	if err != nil {
		return err
	}
	bundle, err := scenario.Generate(spec, time.Now())
	if err != nil {
		return err
	}
	if err := privatefile.Mkdir(*output); err != nil {
		return err
	}
	for name, value := range map[string]any{"bundle.json": bundle, "gateway.json": bundle.Gateway(), "spec.json": bundle.Spec} {
		document, err := json.MarshalIndent(value, "", "  ")
		if err != nil {
			return err
		}
		if err := writeExclusiveFile(filepath.Join(*output, name), append(document, '\n')); err != nil {
			return err
		}
	}
	backup, err := scenario.RenderBackup(*bundle)
	if err != nil {
		return err
	}
	if err := writeExclusiveFile(filepath.Join(*output, "configuration-backup.zip"), backup); err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "Generated scenario %s revision %d with %d placements in %s. No credentials printed.\n", spec.ID, spec.Revision, len(spec.Placements), *output)
	return err
}

func synthesizeScenario(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("scenario synthesize", flag.ContinueOnError)
	flags.SetOutput(stderr)
	filename := flags.String("input", "", "synthetic enterprise input JSON")
	revision := flags.Int("revision", 1, "scenario release revision")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *filename == "" {
		return errors.New("synthesize requires --input")
	}
	file, err := os.Open(*filename)
	if err != nil {
		return err
	}
	defer file.Close()
	const inputLimit = 8 << 10
	raw, err := io.ReadAll(io.LimitReader(file, inputLimit+1))
	if err != nil || len(raw) > inputLimit {
		return errors.New("enterprise input is unreadable or oversized")
	}
	if err := scenario.CheckJSON(raw); err != nil {
		return err
	}
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	var input job.EnterpriseInput
	if err := decoder.Decode(&input); err != nil {
		return err
	}
	spec, err := scenario.SynthesizeEnterprise(input, *revision)
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(stdout)
	encoder.SetIndent("", "  ")
	return encoder.Encode(spec)
}

func readScenarioSpec(filename string) (scenario.Spec, error) {
	file, err := os.Open(filename)
	if err != nil {
		return scenario.Spec{}, err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, scenario.MaxSpecBytes+1))
	if err != nil || len(raw) > scenario.MaxSpecBytes {
		return scenario.Spec{}, errors.New("scenario specification is unreadable or oversized")
	}
	return scenario.DecodeSpec(raw)
}

func inspectScenarioWorkflow(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("scenario "+args[0], flag.ContinueOnError)
	flags.SetOutput(stderr)
	filename := flags.String("spec", "", "scenario specification")
	against := flags.String("against", "", "scenario specification to compare")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	diff := args[0] == "diff"
	if flags.NArg() != 0 || *filename == "" || diff != (*against != "") {
		return errors.New("preview requires --spec; diff requires --spec and --against")
	}
	spec, err := readScenarioSpec(*filename)
	if err != nil {
		return err
	}
	preview, err := scenario.PreviewWorkflow(spec)
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(stdout)
	encoder.SetIndent("", "  ")
	if !diff {
		return encoder.Encode(preview)
	}
	previousSpec, err := readScenarioSpec(*against)
	if err != nil {
		return err
	}
	previous, err := scenario.PreviewWorkflow(previousSpec)
	if err != nil {
		return err
	}
	changes, err := scenario.CompareWorkflows(previous, preview)
	if err != nil {
		return err
	}
	return encoder.Encode(map[string]any{"before": previous, "after": preview, "changed_fields": changes})
}

func loadScenarioBundle(file string) (*scenario.Bundle, error) {
	if file == "" {
		return nil, nil
	}
	return scenario.LoadBundle(file)
}

func loadTerminalScenario(runtime *sensor.Runtime, file string, roleID string) ([]scenario.Credential, error) {
	if file == "" {
		return nil, nil
	}
	bundle, err := scenario.LoadBundle(file)
	if err != nil {
		return nil, err
	}
	persona := runtime.Persona.WithProject(bundle.Spec.ID)
	roles := map[string]string{}
	sshRoles := []string{}
	for _, role := range bundle.Spec.Roles {
		roles[role.ID] = role.Kind
		if role.Kind == "ssh" {
			sshRoles = append(sshRoles, role.ID)
		}
	}
	if roleID == "" {
		if len(sshRoles) != 1 {
			return nil, errors.New("TRAP_SCENARIO_ROLE must select one SSH role")
		}
		roleID = sshRoles[0]
	}
	if roles[roleID] != "ssh" {
		return nil, errors.New("selected scenario role is not an SSH role")
	}
	placements := map[string]string{}
	for _, placement := range bundle.Spec.Placements {
		placements[placement.ID] = placement.RoleID
	}
	persona.ExtraFiles = map[string]string{}
	tree := terminal.NewTree(persona)
	for _, artifact := range bundle.Artifacts {
		if placements[artifact.PlacementID] != roleID {
			continue
		}
		if tree.Dirs[artifact.Path] {
			return nil, errors.New("scenario artifact conflicts with a virtual directory")
		}
		for parent := path.Dir(artifact.Path); parent != "/"; parent = path.Dir(parent) {
			if _, ok := tree.Files[parent]; ok {
				return nil, errors.New("scenario artifact parent conflicts with a virtual file")
			}
		}
		persona.ExtraFiles[artifact.Path] = artifact.Content
	}
	runtime.Persona = persona
	routes := map[string]sensor.ScenarioRoute{}
	for _, destination := range bundle.Spec.Destinations {
		if destination.FromRole != roleID {
			continue
		}
		files := map[string]string{}
		for _, artifact := range bundle.Artifacts {
			if placements[artifact.PlacementID] == destination.ToRole {
				files[artifact.Path] = artifact.Content
			}
		}
		routes[strings.ToLower(destination.Host)] = sensor.ScenarioRoute{
			Role: destination.ToRole, Port: destination.Port, Files: files,
		}
	}
	runtime.ScenarioRoutes = routes
	planted := []scenario.Credential{}
	for _, cred := range bundle.Credentials {
		if placements[cred.PlacementID] == roleID {
			planted = append(planted, cred)
		}
	}
	if err := runtime.SetLoadedScenario(bundle); err != nil {
		return nil, err
	}
	return planted, nil
}

func serveAIDecoy(ctx context.Context, args []string, stderr io.Writer) error {
	flags := flag.NewFlagSet("serve aidecoy", flag.ContinueOnError)
	flags.SetOutput(stderr)
	host := flags.String("host", "127.0.0.1", "listener address")
	port := flags.Int("port", 9083, "listener port")
	gatewayPath := flags.String("gateway", "", "registry file containing only hashes")
	stateDir := flags.String("state-dir", "data", "durable journal directory")
	limit := flags.Int("max-events", 100000, "event capacity; existing evidence is never evicted")
	excerpt := flags.Int("excerpt-bytes", 0, "bounded redacted excerpts, 0 disables")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *gatewayPath == "" || *port < 1 || *port > 65535 {
		return errors.New("invalid aidecoy listener or gateway file")
	}
	if *excerpt < 0 || *excerpt > aidecoy.MaxExcerptBytes {
		return fmt.Errorf("--excerpt-bytes must be between 0 and %d", aidecoy.MaxExcerptBytes)
	}
	gateway, err := scenario.LoadGateway(*gatewayPath)
	if err != nil {
		return err
	}
	registry, err := aidecoy.NewRegistry(gateway.Spec, gateway.Credentials)
	if err != nil {
		return err
	}
	journal, err := decoyjournal.Open(filepath.Join(*stateDir, "ai-events.db"), os.Getenv("TRAP_AIDECOY_EVIDENCE_KEY"), *limit)
	if err != nil {
		return err
	}
	defer journal.Close()
	handler, err := aidecoy.NewHandler(aidecoy.Config{Scenario: gateway.Spec, Credentials: registry, Recorder: journal, ExcerptBytes: *excerpt})
	if err != nil {
		return err
	}
	trusted := os.Getenv("TRAP_AIDECOY_TRUSTED_PROXY")
	if trusted != "" && net.ParseIP(trusted) == nil {
		return errors.New("trusted proxy must be a single IP")
	}
	wrapped := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		peer, _, _ := net.SplitHostPort(r.RemoteAddr)
		if r.URL.Path == "/_aidecoy/healthz" {
			ip := net.ParseIP(peer)
			if ip == nil || !ip.IsLoopback() || (trusted != "" && ip.Equal(net.ParseIP(trusted))) {
				http.NotFound(w, r)
				return
			}
			stats, err := journal.Stats(r.Context())
			if err != nil {
				api.Error(w, 503, "journal_unavailable")
				return
			}
			code := 200
			credentials := registry.Status(time.Now())
			if stats.Remaining == 0 || credentials.Uncovered > 0 {
				code = 503
			}
			api.JSON(w, code, struct {
				decoyjournal.Stats
				Credentials scenario.CredentialStatus `json:"credentials"`
			}{stats, credentials})
			return
		}
		request, ok := trustedProxyRequest(r, trusted)
		if !ok {
			api.Error(w, 400, "invalid_proxy_source")
			return
		}
		handler.ServeHTTP(w, request)
	})
	return httpserver.Run(ctx, httpserver.Defaults(net.JoinHostPort(*host, strconv.Itoa(*port))), wrapped)
}

// A dedicated bridge and loopback-only published listener ensure only the
// configured TLS proxy can supply this header. Public headers are overwritten
// by Caddy. All other callers retain their socket address.
func trustedProxyRequest(r *http.Request, trusted string) (*http.Request, bool) {
	peer, _, _ := net.SplitHostPort(r.RemoteAddr)
	peerIP, trustedIP := net.ParseIP(peer), net.ParseIP(trusted)
	if trustedIP == nil || peerIP == nil || !peerIP.Equal(trustedIP) {
		return r, true
	}
	values := r.Header.Values("X-Forwarded-For")
	if len(values) != 1 {
		return nil, false
	}
	ip := net.ParseIP(strings.TrimSpace(values[0]))
	if ip == nil || ip.IsUnspecified() || ip.IsMulticast() {
		return nil, false
	}
	copy := r.Clone(r.Context())
	copy.RemoteAddr = net.JoinHostPort(ip.String(), "0")
	copy.Header.Del("X-Forwarded-For")
	return copy, true
}

func runAIBackup(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("ai-backup", flag.ContinueOnError)
	flags.SetOutput(stderr)
	database := flags.String("database", "", "journal path")
	output := flags.String("output", "", "new backup path")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *database == "" || *output == "" || flags.NArg() != 0 {
		return errors.New("--database and --output are required")
	}
	journal, err := decoyjournal.ReadOnly(*database, os.Getenv("TRAP_AIDECOY_EVIDENCE_KEY"))
	if err != nil {
		return err
	}
	defer journal.Close()
	if err := journal.Backup(ctx, *output); err != nil {
		return err
	}
	_, err = fmt.Fprintln(stdout, "Created consistent AI journal backup; use ai-verify to check event integrity")
	return err
}

func runAIMigrate(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("ai-migrate", flag.ContinueOnError)
	flags.SetOutput(stderr)
	database := flags.String("database", "", "full existing journal to preserve")
	output := flags.String("output", "", "new expanded journal path; must not exist")
	capacity := flags.Int("max-events", 0, "new hard capacity; must exceed the old capacity")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *database == "" || *output == "" || *capacity < 1 || flags.NArg() != 0 {
		return errors.New("ai-migrate requires --database, --output, --max-events and no positional arguments")
	}
	if err := decoyjournal.MigrateCapacity(ctx, *database, *output, os.Getenv("TRAP_AIDECOY_EVIDENCE_KEY"), *capacity); err != nil {
		return err
	}
	_, err := fmt.Fprintf(stdout, "Created and verified a new AI journal with capacity %d. The source journal was retained; switch the writer separately.\n", *capacity)
	return err
}
