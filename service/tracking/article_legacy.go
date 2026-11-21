package tracking

import (
	"encoding/json"
	"strings"

	nethtml "golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// ArticleForLegacyClient adapts the response to the original mini-program
// renderer. Background assets stay in their section as ordinary images.
func ArticleForLegacyClient(content Content) (Content, error) {
	if content.BodyFormat != "article_v2" || !needsLegacyArticleLayout(content.Body) {
		return content, nil
	}
	var document ArticleDocument
	if err := json.Unmarshal([]byte(content.Body), &document); err != nil {
		return Content{}, ErrUnavailable
	}
	layout, err := legacyArticleLayout(document.LayoutHTML)
	if err != nil {
		return Content{}, ErrUnavailable
	}
	if layout == document.LayoutHTML {
		return content, nil
	}
	document.LayoutHTML = layout
	encoded, err := json.Marshal(document)
	if err != nil {
		return Content{}, ErrUnavailable
	}
	content.Body = string(encoded)
	return content, nil
}

func needsLegacyArticleLayout(value string) bool {
	return strings.Contains(value, "data-background-media-id") ||
		strings.Contains(value, "background-position:") ||
		strings.Contains(value, "justify-content:")
}

func legacyArticleLayout(layout string) (string, error) {
	if !needsLegacyArticleLayout(layout) {
		return layout, nil
	}
	context := &nethtml.Node{Type: nethtml.ElementNode, Data: "div", DataAtom: atom.Div}
	nodes, err := nethtml.ParseFragment(strings.NewReader(layout), context)
	if err != nil {
		return "", err
	}
	var walk func(*nethtml.Node)
	walk = func(node *nethtml.Node) {
		var background string
		attributes := node.Attr[:0]
		for _, attr := range node.Attr {
			switch attr.Key {
			case "data-background-media-id":
				if articleLayoutMediaKind(node.Data, attr.Key) == "image" {
					background = attr.Val
				}
				continue
			case "style":
				styles := strings.Split(attr.Val, ";")
				allowed := styles[:0]
				for _, style := range styles {
					property, _, _ := strings.Cut(style, ":")
					switch property {
					// The original client also matched the suffix of justify-content.
					case "background-position", "background-size", "background-repeat", "justify-content":
						continue
					case "max-width":
						if node.Data == "img" {
							continue
						}
					}
					allowed = append(allowed, style)
				}
				attr.Val = strings.Join(allowed, ";")
			}
			attributes = append(attributes, attr)
		}
		node.Attr = attributes
		if node.Type == nethtml.ElementNode && node.Data == "img" {
			addLegacyImageLimit(node)
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
		if background != "" {
			image := &nethtml.Node{
				Type: nethtml.ElementNode, Data: "img", DataAtom: atom.Img,
				Attr: []nethtml.Attribute{{Key: "data-media-id", Val: background}},
			}
			addLegacyImageLimit(image)
			node.InsertBefore(image, node.FirstChild)
		}
	}
	var out strings.Builder
	for _, node := range nodes {
		walk(node)
		if err := writeArticleLayout(&out, node); err != nil {
			return "", err
		}
	}
	return out.String(), nil
}

func addLegacyImageLimit(node *nethtml.Node) {
	for index, attr := range node.Attr {
		if attr.Key == "style" {
			node.Attr[index].Val = strings.TrimPrefix(attr.Val+";max-width:100%", ";")
			return
		}
	}
	node.Attr = append(node.Attr, nethtml.Attribute{Key: "style", Val: "max-width:100%"})
}
