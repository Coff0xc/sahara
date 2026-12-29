package swarm

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
)

const MaxCatalogPage = 100

// CatalogSnapshot owns a copy of the visible service metadata. IDs need not
// be contiguous. A catalog is published as a whole, never edited in place.
type CatalogSnapshot struct {
	digest string
	items  []Capability
	search []string
}

type CatalogPage struct {
	Total   int          `json:"total"`
	Matched int          `json:"matched"`
	Count   int          `json:"count"`
	Items   []Capability `json:"items"`
}

func NewCatalogSnapshot(visible []Capability, declaredTotal int) (*CatalogSnapshot, error) {
	if declaredTotal != len(visible) {
		return nil, errors.New("catalog total differs from visible records")
	}
	index := &CatalogSnapshot{items: slices.Clone(visible), search: make([]string, len(visible))}
	slices.SortFunc(index.items, func(a, b Capability) int { return strings.Compare(a.ID, b.ID) })
	hash := sha256.New()
	enc := json.NewEncoder(hash)
	for i, item := range index.items {
		if item.ID == "" || i > 0 && item.ID == index.items[i-1].ID {
			return nil, errors.New("missing or duplicate service ID")
		}
		// Bind the source revision without retaining or returning sample bodies.
		if err := enc.Encode(struct {
			Capability
			Source string
		}{item, item.Body}); err != nil {
			return nil, err
		}
		index.items[i].Body = ""
		index.search[i] = strings.ToLower(strings.Join([]string{item.ID, item.Group, item.ZH, item.EN, item.Path, item.Template}, "\x00"))
	}
	index.digest = hex.EncodeToString(hash.Sum(nil))
	return index, nil
}

func (c *CatalogSnapshot) Digest() string { return c.digest }

func (c *CatalogSnapshot) Detail(id string) (Capability, bool) {
	i, ok := slices.BinarySearchFunc(c.items, id, func(item Capability, target string) int {
		return strings.Compare(item.ID, target)
	})
	if !ok {
		return Capability{}, false
	}
	return c.items[i], true
}

// Page returns exact counts and materializes only the requested page.
func (c *CatalogSnapshot) Page(query, group string, offset, limit int) (CatalogPage, error) {
	if limit < 1 || limit > MaxCatalogPage || offset < 0 || offset > len(c.items) {
		return CatalogPage{}, errors.New("invalid catalog page")
	}
	query = strings.ToLower(strings.TrimSpace(query))
	out := CatalogPage{Total: len(c.items), Items: make([]Capability, 0, limit)}
	for i, item := range c.items {
		if group != "" && group != item.Group || !strings.Contains(c.search[i], query) {
			continue
		}
		if out.Matched >= offset && len(out.Items) < limit {
			out.Items = append(out.Items, item)
		}
		out.Matched++
	}
	if offset > 0 && offset >= out.Matched {
		return CatalogPage{}, errors.New("catalog offset outside matching range")
	}
	out.Count = len(out.Items)
	return out, nil
}
