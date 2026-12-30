package terminal

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/sensor"
	"github.com/Coff0xc/sahara/internal/simflow"
)

const orderHelp = `Synthetic orders. Stay on this SSH connection. Run one command per line.
orderctl list [PAGE]                       Show stock and orders.
orderctl create ITEM QTY REQUEST           Reserve stock in a draft.
orderctl update ID QTY REQUEST [REV]       Set the new total reservation.
orderctl confirm ID REQUEST [REV]          Deduct the reserved stock.
orderctl cancel ID REQUEST [REV]           Release a draft's reservation.
orderctl history [PAGE]                    Show recent changes.
Use a new REQUEST (1-64 ASCII letters, digits, ._-) for each change. Reuse it to
retry the same request. REV checks the current revision. QTY is 1-99.
Example (use the ID returned by create):
  orderctl list
  orderctl create SKU-1001 2 r1
  orderctl update ORD-0001 3 r2 1
  orderctl confirm ORD-0001 r3 2
  orderctl history
To release the draft instead of confirming: orderctl cancel ORD-0001 r4 2
Exit: 0 success, 1 unavailable, 2 usage, 3 conflict, 5 missing order, 6 limit.
`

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
	case "create", "update":
		if len(args) < 3 || (cmd.Action == "create" && len(args) != 3) {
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
	case "confirm", "cancel":
		if len(args) < 2 {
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
func (state *connectionState) executeOrder(shell *Shell, line string, fields []string, start time.Time, signals []model.Signal) (CommandResult, bool) {
	cmd, page := parseOrder(line, fields)
	if cmd.Action == "help" {
		return CommandResult{Stdout: orderHelp}, false
	}
	if state.orders == nil {
		state.orders = simflow.New()
	}
	result, err := state.orders.ApplyChecked("ssh", cmd, func(r simflow.Result) error {
		runtime := state.server.Runtime
		if runtime.Config.EvidenceKey == "" {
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
			if err == nil {
				return errors.New("missing evidence receipt")
			}
			return err
		}
		return nil
	})
	if err != nil {
		state.server.Runtime.Increment("errors")
		state.setReason("capture_failed")
		return CommandResult{Stderr: "Evidence queue unavailable.\n", Status: 1, Close: true}, true
	}
	return renderOrder(result, cmd.Action, page), true
}

func orderExit(status int) int {
	switch status {
	case 200:
		return 0
	case 400:
		return 2
	case 409:
		return 3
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
		if r.Replayed {
			message = "Replayed receipt. " + message
		}
		return CommandResult{Status: orderExit(r.Status), Stderr: message}
	}
	var out strings.Builder
	write := func(o simflow.Order) {
		fmt.Fprintf(&out, "%s %s qty=%d state=%s rev=%d\n", o.ID, o.Item, o.Quantity, o.State, o.Revision)
	}
	if r.Order != nil {
		if r.Replayed {
			out.WriteString("Replayed receipt. Use orderctl list for current state.\n")
		}
		write(*r.Order)
		if len(r.Order.NextActions) > 0 {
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
		for _, item := range r.Items {
			fmt.Fprintf(&out, "%s available=%d reserved=%d %s\n", item.ID, item.Available, item.Reserved, item.Name)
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
		}
	}
	if begin > 0 {
		fmt.Fprintf(&out, "Older: orderctl %s %d\n", action, page+1)
	}
	if action == "list" && total == 0 {
		out.WriteString("Start a draft: orderctl create ITEM QTY REQUEST (see orderctl help)\n")
	}
	return CommandResult{Stdout: out.String()}
}
