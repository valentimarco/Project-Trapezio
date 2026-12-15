package invoicepdf

import (
	"strings"

	xhtml "golang.org/x/net/html"
)

// Small aliases keep the HTML walker readable without spreading x/net/html
// types through the renderer.
type htmlNode = xhtml.Node

const (
	htmlElementNode = xhtml.ElementNode
	htmlTextNode    = xhtml.TextNode
)

func htmlParse(s string) (*htmlNode, error) {
	return xhtml.Parse(strings.NewReader(s))
}
