package resume

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/renderer/html"
	xhtml "golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

const pdfTimeout = 60 * time.Second

// The policy stops the page from loading anything, so rendering stays offline.
const pageTemplate = `<!DOCTYPE html><html lang="en"><head><meta charset="utf-8">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'">
<title>Resume</title><style>
body {
  font: 9.2pt/1.32 -apple-system, BlinkMacSystemFont, "Segoe UI", "Helvetica Neue", Helvetica, Arial, sans-serif;
  color: #1A1A1A;
  margin: 0;
}
.resume-header {
  text-align: center;
  margin-bottom: 6pt;
}
.resume-header h1 {
  font-size: 20pt;
  font-weight: 700;
  color: #1B365D;
  text-transform: uppercase;
  letter-spacing: 0.4pt;
  margin: 0 0 2pt;
}
.resume-header p.headline {
  font-size: 10pt;
  color: #333;
  margin: 1pt 0;
}
.resume-header p.contact {
  font-size: 8.6pt;
  color: #333;
  margin: 1pt 0 0;
}
h2 {
  font-size: 10.5pt;
  font-weight: 700;
  color: #1B365D;
  text-transform: uppercase;
  letter-spacing: 0.35pt;
  margin: 9pt 0 4pt;
  padding-bottom: 2pt;
  border-bottom: 1pt solid #1B365D;
  break-after: avoid;
}
h3, h4 {
  font-size: 9.6pt;
  margin: 6pt 0 2pt;
  break-after: avoid;
}
.role-header {
  display: flex;
  justify-content: space-between;
  align-items: baseline;
  gap: 10pt;
  margin: 6pt 0 2pt;
  break-after: avoid;
}
.role-left strong {
  color: #111;
}
.role-left .sep {
  color: #666;
  margin: 0 3pt;
}
.role-date {
  font-style: italic;
  color: #222;
  white-space: nowrap;
  flex-shrink: 0;
}
p {
  margin: 2pt 0;
}
ul, ol {
  margin: 2pt 0 5pt;
  padding-left: 13pt;
}
li {
  margin: 1.5pt 0;
  break-inside: avoid;
}
ul.inline-list {
  list-style: none;
  padding: 0;
  margin: 2pt 0;
}
ul.inline-list li {
  display: inline;
}
ul.inline-list li + li::before {
  content: " | ";
  color: #555;
}
ul.plain-list {
  list-style: none;
  padding: 0;
  margin: 2pt 0;
}
ul.plain-list li {
  margin: 1.5pt 0;
}
ul.edu-list {
  list-style: none;
  padding: 0;
  margin: 2pt 0;
}
ul.edu-list li {
  display: flex;
  justify-content: space-between;
  align-items: baseline;
  gap: 10pt;
  margin: 1.5pt 0;
}
a {
  color: inherit;
  text-decoration: none;
}
</style></head><body>%s</body></html>`

// renderHTML converts resume Markdown to styled HTML with executive layout
// structure while keeping master.md's block structure unchanged for tailoring.
func renderHTML(markdown string) (string, error) {
	var raw bytes.Buffer
	// Keep line breaks: contact details and job lines are often one per line.
	md := goldmark.New(goldmark.WithRendererOptions(html.WithHardWraps()))
	if err := md.Convert([]byte(markdown), &raw); err != nil {
		return "", fmt.Errorf("convert markdown: %w", err)
	}

	doc, err := xhtml.Parse(bytes.NewReader(raw.Bytes()))
	if err != nil {
		return "", fmt.Errorf("parse html: %w", err)
	}
	body := findElement(doc, "body")
	if body == nil {
		return raw.String(), nil
	}

	transformHeader(body)
	transformSections(body)

	var out bytes.Buffer
	for c := body.FirstChild; c != nil; c = c.NextSibling {
		if err := xhtml.Render(&out, c); err != nil {
			return "", fmt.Errorf("render html: %w", err)
		}
	}
	return out.String(), nil
}

// RenderPDF prints Markdown to a Letter-size PDF with the installed Chrome.
func RenderPDF(ctx context.Context, markdown string) ([]byte, error) {
	body, err := renderHTML(markdown)
	if err != nil {
		return nil, err
	}

	// The timeout covers the whole browser, which exists only for this page.
	ctx, cancel := context.WithTimeout(ctx, pdfTimeout)
	defer cancel()
	ctx, closeBrowser := chromedp.NewContext(ctx)
	defer closeBrowser()

	// A data URL keeps the resume in memory: no temporary file, no web server.
	doc := fmt.Sprintf(pageTemplate, body)
	err = chromedp.Do(ctx, chromedp.Navigate("data:text/html;base64,"+base64.StdEncoding.EncodeToString([]byte(doc))))
	if errors.Is(err, exec.ErrNotFound) {
		return nil, errors.New("create PDF: Google Chrome is not installed")
	}
	if err != nil {
		return nil, fmt.Errorf("create PDF: %w", err)
	}
	pdf, err := chromedp.Run(ctx, chromedp.PrintToPDF(
		chromedp.PDFPaper(chromedp.PaperLetter), chromedp.PDFMargins(0.45, 0.55, 0.45, 0.55)))
	if err != nil {
		return nil, fmt.Errorf("create PDF: %w", err)
	}
	return pdf, nil
}

func transformHeader(body *xhtml.Node) {
	var collected []*xhtml.Node
	var paras []*xhtml.Node
	first := body.FirstChild
	for n := first; n != nil; {
		next := n.NextSibling
		if isElem(n, "h2") {
			break
		}
		if isElem(n, "h1") || isElem(n, "p") {
			collected = append(collected, n)
			if isElem(n, "p") {
				paras = append(paras, n)
			}
			n = next
			continue
		}
		if isWhitespaceText(n) {
			collected = append(collected, n)
			n = next
			continue
		}
		break
	}
	if len(collected) == 0 || !isElem(collected[0], "h1") {
		return
	}
	switch len(paras) {
	case 0:
	case 1:
		addClass(paras[0], "contact")
	default:
		addClass(paras[0], "headline")
		addClass(paras[len(paras)-1], "contact")
	}

	header := elem(atom.Header, "header", xhtml.Attribute{Key: "class", Val: "resume-header"})
	body.InsertBefore(header, collected[0])
	for _, n := range collected {
		body.RemoveChild(n)
		header.AppendChild(n)
	}
}

func transformSections(body *xhtml.Node) {
	section := ""
	for n := body.FirstChild; n != nil; {
		next := n.NextSibling
		if isElem(n, "h2") {
			section = strings.ToLower(strings.TrimSpace(textContent(n)))
			n = next
			continue
		}
		if isElem(n, "ul") {
			switch {
			case strings.Contains(section, "certification"):
				addClass(n, "inline-list")
			case strings.Contains(section, "skill"):
				addClass(n, "plain-list")
			case strings.Contains(section, "education"):
				addClass(n, "edu-list")
				transformEducationList(n)
			}
			n = next
			continue
		}
		if isElem(n, "h3") {
			if p := nextElement(n); p != nil {
				if dateNode, ok := singleEmChild(p); ok {
					roleHeader := buildRoleHeader(textContent(n), textContent(dateNode))
					body.InsertBefore(roleHeader, n)
					// Remove any whitespace nodes between h3 and p, plus both elements.
					for cur := n; cur != p; {
						after := cur.NextSibling
						body.RemoveChild(cur)
						cur = after
					}
					next = p.NextSibling
					body.RemoveChild(p)
					n = next
					continue
				}
			}
		}
		n = next
	}
}

func buildRoleHeader(headingText, metaText string) *xhtml.Node {
	role, company := strings.TrimSpace(headingText), ""
	if r, c, ok := strings.Cut(headingText, " | "); ok {
		role, company = strings.TrimSpace(r), strings.TrimSpace(c)
	}
	location, date := "", strings.TrimSpace(metaText)
	if idx := strings.LastIndex(metaText, " | "); idx >= 0 {
		location = strings.TrimSpace(metaText[:idx])
		date = strings.TrimSpace(metaText[idx+len(" | "):])
	}
	detail := company
	if location != "" {
		if detail != "" {
			detail += ", " + location
		} else {
			detail = location
		}
	}

	left := elem(atom.Span, "span", xhtml.Attribute{Key: "class", Val: "role-left"})
	strong := elem(atom.Strong, "strong")
	strong.AppendChild(&xhtml.Node{Type: xhtml.TextNode, Data: role})
	left.AppendChild(strong)
	if detail != "" {
		sep := elem(atom.Span, "span", xhtml.Attribute{Key: "class", Val: "sep"})
		sep.AppendChild(&xhtml.Node{Type: xhtml.TextNode, Data: "|"})
		left.AppendChild(&xhtml.Node{Type: xhtml.TextNode, Data: " "})
		left.AppendChild(sep)
		left.AppendChild(&xhtml.Node{Type: xhtml.TextNode, Data: " " + detail})
	}

	dateSpan := elem(atom.Span, "span", xhtml.Attribute{Key: "class", Val: "role-date"})
	dateSpan.AppendChild(&xhtml.Node{Type: xhtml.TextNode, Data: date})

	div := elem(atom.Div, "div", xhtml.Attribute{Key: "class", Val: "role-header"})
	div.AppendChild(left)
	div.AppendChild(dateSpan)
	return div
}

func transformEducationList(ul *xhtml.Node) {
	for li := ul.FirstChild; li != nil; li = li.NextSibling {
		if !isElem(li, "li") {
			continue
		}
		last := li.LastChild
		for last != nil && isWhitespaceText(last) {
			last = last.PrevSibling
		}
		if last == nil || last.Type != xhtml.TextNode {
			continue
		}
		idx := strings.LastIndex(last.Data, " | ")
		if idx < 0 {
			continue
		}
		before := strings.TrimRight(last.Data[:idx], " ")
		date := strings.TrimSpace(last.Data[idx+len(" | "):])
		last.Data = before

		left := elem(atom.Span, "span", xhtml.Attribute{Key: "class", Val: "edu-left"})
		for c := li.FirstChild; c != nil; {
			next := c.NextSibling
			li.RemoveChild(c)
			left.AppendChild(c)
			c = next
		}
		dateSpan := elem(atom.Span, "span", xhtml.Attribute{Key: "class", Val: "role-date"})
		dateSpan.AppendChild(&xhtml.Node{Type: xhtml.TextNode, Data: date})
		li.AppendChild(left)
		li.AppendChild(dateSpan)
	}
}

func findElement(root *xhtml.Node, tag string) *xhtml.Node {
	if isElem(root, tag) {
		return root
	}
	for c := root.FirstChild; c != nil; c = c.NextSibling {
		if found := findElement(c, tag); found != nil {
			return found
		}
	}
	return nil
}

func nextElement(n *xhtml.Node) *xhtml.Node {
	for cur := n.NextSibling; cur != nil; cur = cur.NextSibling {
		if isWhitespaceText(cur) {
			continue
		}
		if cur.Type == xhtml.ElementNode {
			return cur
		}
		return nil
	}
	return nil
}

func singleEmChild(p *xhtml.Node) (*xhtml.Node, bool) {
	if !isElem(p, "p") {
		return nil, false
	}
	var em *xhtml.Node
	for c := p.FirstChild; c != nil; c = c.NextSibling {
		if isWhitespaceText(c) {
			continue
		}
		if isElem(c, "em") && em == nil {
			em = c
			continue
		}
		return nil, false
	}
	return em, em != nil
}

func textContent(n *xhtml.Node) string {
	var b strings.Builder
	var walk func(*xhtml.Node)
	walk = func(x *xhtml.Node) {
		if x.Type == xhtml.TextNode {
			b.WriteString(x.Data)
			return
		}
		for c := x.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}

func isElem(n *xhtml.Node, tag string) bool {
	return n != nil && n.Type == xhtml.ElementNode && n.Data == tag
}

func isWhitespaceText(n *xhtml.Node) bool {
	return n != nil && n.Type == xhtml.TextNode && strings.TrimSpace(n.Data) == ""
}

func elem(a atom.Atom, tag string, attrs ...xhtml.Attribute) *xhtml.Node {
	return &xhtml.Node{Type: xhtml.ElementNode, DataAtom: a, Data: tag, Attr: attrs}
}

func addClass(n *xhtml.Node, class string) {
	for i := range n.Attr {
		if n.Attr[i].Key == "class" {
			n.Attr[i].Val = strings.TrimSpace(n.Attr[i].Val + " " + class)
			return
		}
	}
	n.Attr = append(n.Attr, xhtml.Attribute{Key: "class", Val: class})
}
