package resume

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os/exec"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/renderer/html"
)

const pdfTimeout = 60 * time.Second

// The policy stops the page from loading anything, so rendering stays offline.
const pageTemplate = `<!DOCTYPE html><html lang="en"><head><meta charset="utf-8">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'">
<title>Resume</title><style>
body { font: 10.5pt/1.4 Helvetica, Arial, sans-serif; color: #111; margin: 0; }
h1 { font-size: 20pt; margin: 0 0 2pt; }
h2 { font-size: 12.5pt; margin: 13pt 0 5pt; padding-bottom: 2pt; border-bottom: 0.75pt solid #999; }
h3, h4 { font-size: 11pt; margin: 9pt 0 2pt; }
h2, h3, h4 { break-after: avoid; }
p { margin: 3pt 0; }
ul, ol { margin: 3pt 0; padding-left: 15pt; }
li { margin: 2pt 0; break-inside: avoid; }
a { color: inherit; text-decoration: none; }
</style></head><body>%s</body></html>`

// RenderPDF prints Markdown to a Letter-size PDF with the installed Chrome.
func RenderPDF(ctx context.Context, markdown string) ([]byte, error) {
	var body bytes.Buffer
	// Keep line breaks: contact details and job lines are often one per line.
	md := goldmark.New(goldmark.WithRendererOptions(html.WithHardWraps()))
	if err := md.Convert([]byte(markdown), &body); err != nil {
		return nil, fmt.Errorf("convert markdown: %w", err)
	}

	// The timeout covers the whole browser, which exists only for this page.
	ctx, cancel := context.WithTimeout(ctx, pdfTimeout)
	defer cancel()
	ctx, closeBrowser := chromedp.NewContext(ctx)
	defer closeBrowser()

	// A data URL keeps the resume in memory: no temporary file, no web server.
	doc := fmt.Sprintf(pageTemplate, body.String())
	err := chromedp.Do(ctx, chromedp.Navigate("data:text/html;base64,"+base64.StdEncoding.EncodeToString([]byte(doc))))
	if errors.Is(err, exec.ErrNotFound) {
		return nil, errors.New("create PDF: Google Chrome is not installed")
	}
	if err != nil {
		return nil, fmt.Errorf("create PDF: %w", err)
	}
	pdf, err := chromedp.Run(ctx, chromedp.PrintToPDF(
		chromedp.PDFPaper(chromedp.PaperLetter), chromedp.PDFMargins(0.6, 0.7, 0.6, 0.7)))
	if err != nil {
		return nil, fmt.Errorf("create PDF: %w", err)
	}
	return pdf, nil
}
