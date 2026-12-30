package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

// prompter asks the user for text. Reads stop when ctx is cancelled, so Ctrl-C
// works while a prompt is waiting.
type prompter struct {
	ctx context.Context
	raw io.Reader
	in  *bufio.Reader
	out io.Writer
}

func newPrompter(ctx context.Context, in io.Reader, out io.Writer) *prompter {
	return &prompter{ctx: ctx, raw: in, in: bufio.NewReader(in), out: out}
}

func (p *prompter) readLine() (string, error) {
	type result struct {
		s   string
		err error
	}
	c := make(chan result, 1)
	go func() {
		s, err := p.in.ReadString('\n')
		c <- result{s, err}
	}()
	select {
	case r := <-c:
		return r.s, r.err
	case <-p.ctx.Done():
		return "", p.ctx.Err()
	}
}

func (p *prompter) line(label string) (string, error) {
	for {
		fmt.Fprintf(p.out, "%s: ", label)
		s, err := p.readLine()
		if s = strings.TrimSpace(s); s != "" {
			return s, nil
		}
		if p.ctx.Err() != nil {
			return "", p.ctx.Err()
		}
		if err != nil {
			return "", errors.New("no more input")
		}
	}
}

func (p *prompter) optionalLine(label string) (string, error) {
	fmt.Fprintf(p.out, "%s: ", label)
	s, err := p.readLine()
	if p.ctx.Err() != nil {
		return "", p.ctx.Err()
	}
	if s = strings.TrimSpace(s); s != "" {
		return s, nil
	}
	if err != nil {
		return "", errors.New("no more input")
	}
	return "", nil
}

func (p *prompter) paste() (string, error) {
	fmt.Fprintf(p.out, "Paste the full job description, then type %s on its own line:\n", pasteEnd)
	defer allowLongLines(p.raw)()

	var b strings.Builder
	for b.Len() <= maxDescription {
		s, err := p.readLine()
		if strings.TrimSpace(s) == pasteEnd {
			break
		}
		b.WriteString(s)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", err
		}
	}
	return readDescription(strings.NewReader(b.String()))
}

// allowLongLines turns off the terminal's line buffering, which on macOS
// silently cuts pasted lines at 1024 bytes. It returns a func that restores the
// terminal, and does nothing when in is not a terminal.
func allowLongLines(in io.Reader) func() {
	f, ok := in.(*os.File)
	if !ok {
		return func() {}
	}
	stty := func(args ...string) (string, error) {
		cmd := exec.Command("stty", args...)
		cmd.Stdin = f
		out, err := cmd.Output()
		return strings.TrimSpace(string(out)), err
	}
	saved, err := stty("-g")
	if err != nil {
		return func() {}
	}
	if _, err := stty("-icanon"); err != nil {
		return func() {}
	}
	return func() { _, _ = stty(saved) }
}
