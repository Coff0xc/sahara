package atomicview

import (
	"bytes"
	"errors"
	"io"
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"
)

const MaxStaticBytes = 64 << 10

var errStatic = errors.New("expected a local, non-sensitive static business fragment (64 KiB, 512 elements, 20 levels maximum)")

// StaticNode is transient analysis input, never an output format. Only closed
// layout tokens and registry bindings may leave the offline importer.
type StaticNode struct {
	Tag      string            `json:"-"`
	Attr     map[string]string `json:"-"`
	Text     string            `json:"-"`
	Children []*StaticNode     `json:"-"`
}

func (n *StaticNode) PlainText() string {
	var b strings.Builder
	var collect func(*StaticNode)
	collect = func(current *StaticNode) {
		if current.Text != "" {
			b.WriteString(current.Text)
			b.WriteByte(' ')
		}
		for _, child := range current.Children {
			collect(child)
		}
	}
	collect(n)
	return strings.TrimSpace(b.String())
}

var staticStyleValue = regexp.MustCompile(`^[a-zA-Z0-9#%., /()_-]+$`)
var forbiddenHint = regexp.MustCompile(`(?i)(password|passcode|sign[\s_-]?in|log[\s_-]?in|credit[\s_-]?card|checkout[\s_-]?form|credential|验证码|密码|口令|登录|登入|银行卡|支付密码|身份证)`)

func staticAttributes(tag string, attrs []html.Attribute) bool {
	if !oneOf(tag, "html head body meta title main header footer nav aside section article div span p h1 h2 h3 h4 h5 h6 ul ol li dl dt dd table caption colgroup col thead tbody tfoot tr th td button a strong small b em i u s br hr time data mark address blockquote figure figcaption details summary code pre label") {
		return false
	}
	seen := map[string]bool{}
	for _, a := range attrs {
		k, v := a.Key, strings.TrimSpace(a.Val)
		if a.Namespace != "" || seen[k] || len(v) > 512 || forbiddenHint.MatchString(v) {
			return false
		}
		seen[k] = true
		switch k {
		case "id", "class", "role", "aria-label", "aria-hidden", "aria-labelledby", "aria-describedby", "lang", "dir", "title", "scope", "colspan", "rowspan", "datetime", "data-area", "data-span", "data-view", "data-gap", "data-palette", "data-region", "data-field", "data-action", "data-density", "data-radius", "data-accent":
		case "type":
			if tag != "button" || !strings.EqualFold(v, "button") {
				return false
			}
		case "charset":
			if tag != "meta" || !strings.EqualFold(v, "utf-8") {
				return false
			}
		case "name":
			if tag != "meta" || v != "viewport" {
				return false
			}
		case "content":
			if tag != "meta" {
				return false
			}
		case "style":
			for _, decl := range strings.Split(strings.ToLower(v), ";") {
				if strings.TrimSpace(decl) == "" {
					continue
				}
				key, value, ok := strings.Cut(decl, ":")
				if !ok || !oneOf(strings.TrimSpace(key), "--accent display gap row-gap column-gap grid-column grid-template-columns align-items justify-content flex-direction flex-wrap padding margin border border-radius width max-width color background background-color font-size font-weight text-align") || !staticStyleValue.MatchString(value) || strings.Contains(value, "url") || strings.Contains(value, "expression") {
					return false
				}
			}
		default:
			return false
		}
	}
	return true
}

// The HTML tokenizer collapses duplicate names before exposing attributes.
// Our subset requires assigned values. Count assignments outside quotes in
// the original token, before decoding entities can change its buffer.
func assignments(raw []byte) int {
	var quote byte
	count := 0
	for _, b := range raw {
		if quote != 0 {
			if b == quote {
				quote = 0
			}
			continue
		}
		switch b {
		case '\'', '"':
			quote = b
		case '=':
			count++
		}
	}
	return count
}

// ParseStatic validates the token stream before HTML5 tree repair.
// Neither the tokenizer nor the parser fetches assets or evaluates scripts.
func ParseStatic(data []byte) (*StaticNode, error) {
	if len(data) == 0 || len(data) > MaxStaticBytes || !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return nil, errStatic
	}
	z := html.NewTokenizer(bytes.NewReader(data))
	count := 0
	for {
		typ := z.Next()
		if typ == html.ErrorToken {
			if z.Err() != io.EOF {
				return nil, errStatic
			}
			break
		}
		switch typ {
		case html.StartTagToken, html.SelfClosingTagToken:
			count++
			attrs := assignments(z.Raw())
			tok := z.Token()
			if count > 512 || attrs != len(tok.Attr) || !staticAttributes(tok.Data, tok.Attr) {
				return nil, errStatic
			}
		case html.TextToken:
			if forbiddenHint.Match(z.Text()) {
				return nil, errStatic
			}
		}
	}
	doc, err := html.Parse(bytes.NewReader(data))
	if err != nil {
		return nil, errStatic
	}
	var body *StaticNode
	count = 0
	var walk func(*html.Node, int) (*StaticNode, error)
	walk = func(src *html.Node, depth int) (*StaticNode, error) {
		count++
		if depth > 20 || count > 520 || src.Namespace != "" {
			return nil, errStatic
		}
		n := &StaticNode{Tag: src.Data, Attr: map[string]string{}}
		if n.Tag == "body" {
			body = n
		}
		for _, a := range src.Attr {
			n.Attr[a.Key] = a.Val
		}
		var direct strings.Builder
		for c := src.FirstChild; c != nil; c = c.NextSibling {
			switch c.Type {
			case html.TextNode:
				direct.WriteString(c.Data)
			case html.ElementNode:
				child, e := walk(c, depth+1)
				if e != nil {
					return nil, e
				}
				n.Children = append(n.Children, child)
			}
		}
		n.Text = strings.Join(strings.Fields(direct.String()), " ")
		return n, nil
	}
	if _, err = walk(doc, 0); err != nil || body == nil || len(body.Children) == 0 {
		return nil, errStatic
	}
	return body, nil
}
