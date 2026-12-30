package terminal

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/sensor"
	"github.com/Coff0xc/sahara/internal/simflow"
)

const orderHelp = `Synthetic orders. Each SSH connection starts with its own temporary book.
orderctl list [PAGE]                   Stock, orders and next actions.
orderctl history [PAGE]                Changes, newest page first.
orderctl create ITEM QTY REQUEST       Reserve stock or maintenance slots.
orderctl update ID QTY REQUEST [REV]   Change draft quantity.
orderctl confirm ID REQUEST [REV]      Confirm the reservation.
orderctl cancel ID REQUEST [REV]       Release a draft.
orderctl dispatch ID REQUEST REV       Ship all confirmed units.
orderctl receive ID QTY REQUEST REV    Accept this many units in transit.
orderctl return ID REQUEST REV         Return all remaining units to stock.
orderctl settle ID REQUEST REV         Settle for accepted units only.
orderctl start ID REQUEST REV          Begin simulated maintenance.
orderctl complete ID REQUEST REV       Finish and release slots.
New REQUEST per change (1-64 ASCII letters, digits, ._-). Retry unchanged with
the same REQUEST. Use the current REV from list. QTY is 1-99.
If receive_min equals transit, receive all or return the balance.
Example (use the returned ID and revisions):
  orderctl list
  orderctl create SKU-1001 2 r1
  orderctl confirm ORD-0001 r2 1
  orderctl dispatch ORD-0001 r3 2
  orderctl receive ORD-0001 1 r4 3
  orderctl return ORD-0001 r5 4
  orderctl settle ORD-0001 r6 5
  orderctl history
Exit: 0 success, 1 unavailable, 2 usage, 3 conflict, 4 disabled, 5 missing, 6 limit.
`

const workspaceHelp = `
Optional handoff for synthetic orders only (all channels on this connection):
orderctl workspace_create   Start an empty shared book. Save the code shown once.
orderctl workspace_open     In a shell, enter the code at the hidden prompt only.
orderctl workspace_leave    Return to the temporary book. Shared orders remain.
After reconnecting, open again with the code while the shared book is valid.
Use only a simulation code. Never enter a password or pass a code as an argument.
`

const orderCodePrefix = "sf1."

var pastedOrderCode = regexp.MustCompile(regexp.QuoteMeta(orderCodePrefix) + "[A-Za-z0-9_-]{32}")

// The second line is data, never an SSH command. Reuse the bounded line
// discipline (including CRLF, edits and interrupt) but discard every echo.
func (state *connectionState) readOrderCode(reader *bufio.Reader, channel io.Writer, pty *virtualPTY) (string, bool, error) {
	if _, err := io.WriteString(channel, "Simulation resume code (hidden): "); err != nil {
		return "", false, err
	}
	var code string
	var oversized bool
	var err error
	if pty != nil {
		code, oversized, err = pty.readLine(reader, io.Discard, state.touch)
		if writeErr := pty.write(channel, "\n"); writeErr != nil {
			return "", false, writeErr
		}
	} else {
		code, oversized, err = readSSHLine(reader)
		if _, writeErr := io.WriteString(channel, "\n"); writeErr != nil {
			return "", false, writeErr
		}
	}
	if errors.Is(err, io.EOF) {
		// A missing second line must not inherit the previous exit status.
		return "", false, nil
	}
	return code, oversized, err
}

// Only literal fields are accepted. No shell expansion, pipelines or redirects.
func parseOrder(line string, fields []string) (simflow.Command, int) {
	invalid := simflow.Command{Action: "invalid"}
	if len(line) > InputBytes || !utf8.ValidString(line) || strings.ContainsAny(line, "\r\n\v\f") ||
		len(fields) < 2 || fields[0] != "orderctl" {
		return invalid, 0
	}
	cmd := simflow.Command{Action: fields[1]}
	args := fields[2:]
	switch cmd.Action {
	case "help", "--help":
		if len(args) == 0 {
			return simflow.Command{Action: "help"}, 0
		}
		return invalid, 0
	case "workspace_create", "workspace_open", "workspace_leave":
		if len(args) != 0 {
			return invalid, 0
		}
		return cmd, 0
	case "list", "history":
		if len(args) == 0 {
			return cmd, 1
		}
		if len(args) == 1 {
			if page, err := strconv.ParseUint(args[0], 10, 8); err == nil && page > 0 {
				return cmd, int(page)
			}
		}
		return invalid, 0
	case "create", "update", "receive":
		if len(args) < 3 || (cmd.Action == "create" && len(args) != 3) || (cmd.Action == "receive" && len(args) != 4) {
			return invalid, 0
		}
		qty, err := strconv.ParseUint(args[1], 10, 8)
		if err != nil || qty < 1 || qty > 99 {
			return invalid, 0
		}
		cmd.Quantity = int(qty)
		if cmd.Action == "create" {
			cmd.Item = args[0]
		} else {
			cmd.ID = args[0]
		}
		args = args[2:]
	case "confirm", "cancel", "dispatch", "return", "settle", "start", "complete":
		if len(args) < 2 || (cmd.Action != "confirm" && cmd.Action != "cancel" && len(args) != 3) {
			return invalid, 0
		}
		cmd.ID, args = args[0], args[1:]
	default:
		return invalid, 0
	}
	cmd.RequestID = args[0]
	if len(args) > 2 {
		return invalid, 0
	}
	if len(args) == 2 {
		revision, err := strconv.ParseUint(args[1], 10, 31)
		if err != nil || revision == 0 {
			return invalid, 0
		}
		cmd.Revision = int(revision)
	}
	return cmd, 0
}

// The caller holds commandMu. The bool distinguishes attempts recorded here
// from static help, which follows the usual SSH command recording path.
func (state *connectionState) executeOrder(shell *Shell, line string, fields []string, resumeCode string, start time.Time, signals []model.Signal) (CommandResult, bool) {
	cmd, page := parseOrder(line, fields)
	runtime := state.server.Runtime
	if cmd.Action == "help" {
		help := orderHelp
		if runtime.SimFlowEnabled() {
			help += workspaceHelp
		}
		return CommandResult{Stdout: help}, false
	}
	if cmd.Action == "workspace_open" && shell.channelMode == "exec" {
		cmd.Action = "invalid"
	}
	if state.orders == nil {
		state.orders = runtime.NewSimFlowSession()
	}
	captureFailed := false
	accept := func(r simflow.Result) error {
		if runtime.Config.EvidenceKey == "" {
			captureFailed = true
			return errors.New("missing evidence key")
		}
		obs := state.observation("simflow", signals, "")
		obs.SimFlow = model.NewSimFlowResult("ssh", cmd.Action, r)
		summary := obs.SimFlow.Summary()
		capture := &model.TerminalCapture{
			ChannelID: shell.ChannelID, ChannelMode: shell.channelMode, Action: "command", MetadataOnly: true,
			OffsetMS: time.Since(state.started).Milliseconds(), DurationMS: time.Since(start).Milliseconds(),
			ExitStatus: orderExit(r.Status), InputRejected: r.Status == 400,
		}
		ctx, cancel := context.WithTimeout(state.ctx, 5*time.Second)
		defer cancel()
		recorded, err := runtime.RecordWithStatus(ctx, state.peer, obs, summary, summary, capture)
		// A durable local record can wait for the center to reconnect.
		if recorded == sensor.NotRecorded {
			captureFailed = true
			if err == nil {
				return errors.New("missing evidence receipt")
			}
			return err
		}
		return nil
	}
	var result simflow.Result
	var issued string
	var err error
	switch cmd.Action {
	case "workspace_create", "workspace_open", "workspace_leave":
		result, issued, err = state.orders.WorkspaceChecked(cmd.Action, resumeCode, accept)
	default:
		result, err = state.orders.ApplyChecked("ssh", cmd, accept)
	}
	if err != nil {
		runtime.Increment("errors")
		if !captureFailed {
			return CommandResult{Stderr: "orderctl: workspace unavailable. Check orderctl list and retry changes with the same REQUEST.\n", Status: 1}, true
		}
		state.setReason("capture_failed")
		return CommandResult{Stderr: "Evidence queue unavailable.\n", Status: 1, Close: true}, true
	}
	// Only the requesting channel receives a newly issued code. Neither the
	// evidence callback nor the generic SSH recorder sees this output.
	if result.Status == 200 {
		switch cmd.Action {
		case "workspace_create":
			return CommandResult{Stdout: "workspace_created: empty shared book. Save this simulation code now.\nresume_code=" + issued + "\nNext: orderctl list\n"}, true
		case "workspace_open":
			return CommandResult{Stdout: "workspace_opened: shared book. Next: orderctl list\n"}, true
		case "workspace_leave":
			return CommandResult{Stdout: "workspace_left: temporary book. Next: orderctl list\n"}, true
		}
	}
	reply := renderOrder(result, cmd.Action, page)
	if runtime.SimFlowEnabled() && (cmd.Action == "list" || cmd.Action == "history") && result.Status == 200 {
		book := "temporary"
		if state.orders.Shared() {
			book = "shared"
		}
		reply.Stdout = "Book: " + book + "\n" + reply.Stdout
	}
	return reply, true
}

func orderExit(status int) int {
	switch status {
	case 200:
		return 0
	case 400:
		return 2
	case 409:
		return 3
	case 403:
		return 4
	case 404:
		return 5
	case 429:
		return 6
	default:
		return 1
	}
}

func renderOrder(r simflow.Result, action string, page int) CommandResult {
	if r.Status != 200 {
		message := "orderctl: " + r.Code + ". See orderctl help.\n"
		switch r.Code {
		case "receipt_limit":
			message = "orderctl: receipt_limit. Check orderctl list for available actions. Existing requests can still be replayed unchanged.\n"
		case "workspace_attached", "workspace_unavailable":
			message = "orderctl: " + r.Code + ". Use orderctl workspace_leave to detach a shared book.\n"
		}
		if r.Replayed {
			message = "Replayed receipt. " + message
		}
		return CommandResult{Status: orderExit(r.Status), Stderr: message}
	}
	var out strings.Builder
	write := func(o simflow.Order) {
		fmt.Fprintf(&out, "%s %s qty=%d state=%s rev=%d", o.ID, o.Item, o.Quantity, o.State, o.Revision)
		if o.Dispatched > 0 {
			fmt.Fprintf(&out, " shipped=%d received=%d returned=%d transit=%d", o.Dispatched, o.Received, o.Returned, o.InTransit)
		}
		if action != "history" && !r.Replayed && o.ReceiveMin > 0 {
			fmt.Fprintf(&out, " receive_min=%d", o.ReceiveMin)
		}
		if o.State == "settled" {
			fmt.Fprintf(&out, " settled_cents=%d", o.SettledCents)
		}
		if action == "list" && len(o.NextActions) > 0 {
			fmt.Fprintf(&out, " next=%s", strings.Join(o.NextActions, ","))
		}
	}
	if r.Order != nil {
		if r.Replayed {
			out.WriteString("Replayed receipt. Use orderctl list for current state.\n")
		}
		write(*r.Order)
		out.WriteByte('\n')
		if !r.Replayed && len(r.Order.NextActions) > 0 {
			fmt.Fprintf(&out, "Next: %s\n", strings.Join(r.Order.NextActions, ", "))
		}
		return CommandResult{Stdout: out.String()}
	}
	// Stay inside the SSH output budget even with a full order book.
	const pageSize = 10
	total := len(r.History)
	title := "History"
	if action == "list" {
		title = "Orders"
		fmt.Fprintf(&out, "Regular receipts: %d left (%d reserved). Next: %s\n", r.ReceiptsRemaining, r.ReceiptsReserved, strings.Join(r.NextActions, ", "))
		for _, item := range r.Items {
			fmt.Fprintf(&out, "%s available=%d reserved=%d %s", item.ID, item.Available, item.Reserved, item.Name)
			if item.UnitPriceCents > 0 {
				fmt.Fprintf(&out, " unit_cents=%d", item.UnitPriceCents)
			} else {
				fmt.Fprintf(&out, " in_progress=%d", item.InProgress)
			}
			out.WriteByte('\n')
		}
		total = len(r.Orders)
	}
	fmt.Fprintf(&out, "%s: %d (page %d)\n", title, total, page)
	end := total - (page-1)*pageSize
	begin := max(0, end-pageSize)
	for i := begin; i < end; i++ {
		if action == "list" {
			write(r.Orders[i])
		} else {
			event := r.History[i]
			fmt.Fprintf(&out, "#%d %s ", event.Sequence, event.Action)
			write(event.Order)
			fmt.Fprintf(&out, " action_qty=%d", event.Quantity)
		}
		out.WriteByte('\n')
	}
	if begin > 0 {
		fmt.Fprintf(&out, "Older: orderctl %s %d\n", action, page+1)
	}
	if page > 1 {
		fmt.Fprintf(&out, "Newer: orderctl %s %d\n", action, page-1)
	}
	if action == "list" && total == 0 && slices.Contains(r.NextActions, "create") {
		out.WriteString("Start a draft: orderctl create ITEM QTY REQUEST (see orderctl help)\n")
	}
	return CommandResult{Stdout: out.String()}
}
