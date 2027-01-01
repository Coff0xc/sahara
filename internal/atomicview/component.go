package atomicview

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

const MaxBytes = 16 << 10

type component struct {
	Version    int               `json:"version"`
	Authorized bool              `json:"authorized"`
	Synthetic  bool              `json:"synthetic"`
	Resource   string            `json:"resource"`
	Palette    string            `json:"palette"`
	Density    string            `json:"density"`
	Radius     string            `json:"radius"`
	Bindings   map[string]string `json:"bindings"`
	Layout     node              `json:"layout"`
	Card       *node             `json:"card,omitempty"`
}

type node struct {
	Kind     string `json:"kind"`
	Tone     string `json:"tone,omitempty"`
	Slot     string `json:"slot,omitempty"`
	Gap      *int   `json:"gap,omitempty"`
	Padding  *int   `json:"padding,omitempty"`
	Radius   *int   `json:"radius,omitempty"`
	Align    string `json:"align,omitempty"`
	Children []node `json:"children,omitempty"`
}

// View cannot be populated by JSON unmarshalling. Only Compile creates a
// usable view, including when reading a manually changed embedded file.
type View struct {
	resource, fragment string
	data               []byte
}

func (v View) Resource() string { return v.resource }
func (v View) Template() string { return v.fragment }
func (v View) JSON() []byte     { return bytes.Clone(v.data) }

var (
	keyPattern   = regexp.MustCompile("^[a-z][a-z0-9_]*$")
	slotPattern  = regexp.MustCompile("^[fa]([1-9]|[12][0-9]|3[0-2])$")
	errMalformed = errors.New("expected one strict UTF-8 component object (maximum 16 KiB)")
)

// DisallowUnknownFields alone accepts case-folded and duplicate keys, which
// can make the reviewed document disagree with what actually renders.
func checkTokens(d *json.Decoder, depth int) bool {
	if depth > 18 {
		return false
	}
	token, err := d.Token()
	if err != nil || token == nil {
		return false
	}
	switch token {
	case json.Delim('{'):
		seen := map[string]bool{}
		for d.More() {
			k, err := d.Token()
			key, ok := k.(string)
			if err != nil || !ok || !keyPattern.MatchString(key) || seen[key] {
				return false
			}
			seen[key] = true
			if !checkTokens(d, depth+1) {
				return false
			}
		}
	case json.Delim('['):
		for d.More() {
			if !checkTokens(d, depth+1) {
				return false
			}
		}
	default:
		return true
	}
	_, err = d.Token()
	return err == nil
}

func Compile(data []byte) (View, error) {
	if len(data) > MaxBytes || !utf8.Valid(data) || !json.Valid(data) || !checkTokens(json.NewDecoder(bytes.NewReader(data)), 0) {
		return View{}, errMalformed
	}
	var c component
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if dec.Decode(&c) != nil {
		return View{}, errMalformed
	}
	if c.Version != 1 || !c.Authorized || !c.Synthetic {
		return View{}, errors.New("version 1 requires authorized and synthetic both true")
	}
	cat, ok := lookup(c.Resource)
	if !ok {
		return View{}, errors.New("unsupported resource")
	}
	if !oneOf(c.Palette, "teal cobalt ochre slate plum forest brick indigo") || !oneOf(c.Density, "compact normal airy") || !oneOf(c.Radius, "square soft round") {
		return View{}, errors.New("unknown palette, density or radius")
	}
	for slot, b := range c.Bindings {
		if !slotPattern.MatchString(slot) {
			return View{}, errors.New("expected slots f1..f32 or a1..a32")
		}
		if slot[0] == 'a' {
			if !oneOf(b, cat.actions) {
				return View{}, fmt.Errorf("invalid action at %s", slot)
			}
		} else if !oneOf(b, "id state revision quantity tick") && !(strings.HasPrefix(b, "fields.") && oneOf(strings.TrimPrefix(b, "fields."), cat.fields)) {
			return View{}, fmt.Errorf("invalid field at %s", slot)
		}
		if cat.caption(b) == "" {
			return View{}, fmt.Errorf("no caption at %s", slot)
		}
	}
	if c.Layout.Kind != "stack" || c.Card != nil && c.Card.Kind != "stack" {
		return View{}, errors.New("layout must start with stack")
	}
	used := map[string]bool{}
	count := 0
	hasField := false
	var check func(node, int) error
	check = func(n node, depth int) error {
		count++
		if depth > 6 || count > 48 {
			return errors.New("layout exceeds 6 levels or 48 nodes")
		}
		if oneOf(n.Kind, "stack row grid2 grid3 grid4 split side") {
			for _, v := range []*int{n.Gap, n.Padding, n.Radius} {
				if v != nil && (*v < 0 || *v > 32) {
					return fmt.Errorf("invalid spacing at node %d", count)
				}
			}
			if n.Align != "" && !oneOf(n.Align, "start center end stretch") {
				return fmt.Errorf("invalid alignment at node %d", count)
			}
			if n.Slot != "" || len(n.Children) == 0 || (n.Tone != "" && !oneOf(n.Tone, "tint outline")) {
				return fmt.Errorf("invalid container at node %d", count)
			}
			for _, child := range n.Children {
				if err := check(child, depth+1); err != nil {
					return err
				}
			}
			return nil
		}
		if n.Children != nil || n.Tone != "" || n.Gap != nil || n.Padding != nil || n.Radius != nil || n.Align != "" {
			return fmt.Errorf("invalid leaf at node %d", count)
		}
		switch n.Kind {
		case "divider", "heading":
			if n.Slot != "" {
				return fmt.Errorf("unexpected slot at node %d", count)
			}
			return nil
		case "value", "metric", "badge", "action":
			b := c.Bindings[n.Slot]
			if b == "" || used[n.Slot] || (n.Kind == "action") != (n.Slot[0] == 'a') {
				return fmt.Errorf("missing, reused or incompatible binding at node %d", count)
			}
			used[n.Slot] = true
			hasField = hasField || n.Slot[0] == 'f'
		default:
			return fmt.Errorf("unknown kind at node %d", count)
		}
		return nil
	}
	if err := check(c.Layout, 1); err != nil {
		return View{}, err
	}
	if c.Card != nil {
		if !hasField {
			return View{}, errors.New("detail needs a field")
		}
		hasField = false
		if err := check(*c.Card, 1); err != nil {
			return View{}, err
		}
	}
	if !hasField || len(used) != len(c.Bindings) {
		return View{}, errors.New("bind at least one field and use every slot once")
	}
	canonical, err := json.MarshalIndent(c, "", "  ")
	if err != nil || len(canonical)+1 > MaxBytes {
		return View{}, errors.New("normalized document exceeds size limit")
	}
	return View{c.Resource, c.render(cat), append(canonical, '\n')}, nil
}

func oneOf(s, list string) bool { return slices.Contains(strings.Fields(list), s) }
