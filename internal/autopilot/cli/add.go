package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/Milua25/go-job-application-tracker/internal/autopilot/job"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/settings"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/source"
	"github.com/Milua25/go-job-application-tracker/internal/autopilot/style"
)

const (
	pasteEnd          = "END"
	maxDescription    = 1 << 20
	shortDescription  = 500
	defaultConfigPath = "config.yaml"
)

type addOptions struct {
	config, url, file, jobID string
	title, company, location string
}

type fetcher interface {
	Fetch(ctx context.Context, url string) (*job.Job, error)
}

func runAdd(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer) error {
	o, err := parseAdd(args, errOut)
	if err != nil {
		return err
	}
	s, err := settings.Load(o.config)
	if err != nil {
		return err
	}
	st, closeDB, err := openStore(ctx, s)
	if err != nil {
		return err
	}
	defer closeDB()
	return add(ctx, o, source.NewPageFetcher(source.NewHTTPClient()), st, in, out)
}

func parseAdd(args []string, errOut io.Writer) (addOptions, error) {
	var o addOptions
	fs := flag.NewFlagSet("add", flag.ContinueOnError)
	fs.SetOutput(errOut)
	fs.Usage = func() {
		fmt.Fprint(errOut, "Usage:\n  autopilot add <url>\n  autopilot add --file <job.txt> [<url>]\n"+
			"  autopilot add --job <id> [--file <job.txt>]\n\nOptions:\n")
		fs.PrintDefaults()
	}
	fs.StringVar(&o.config, "config", defaultConfigPath, "path to the settings file")
	fs.StringVar(&o.file, "file", "", "read the job description from this text file")
	fs.StringVar(&o.jobID, "job", "", "supply the description for a saved job, by ID")
	fs.StringVar(&o.title, "title", "", "job title")
	fs.StringVar(&o.company, "company", "", "company name")
	fs.StringVar(&o.location, "location", "", "job location")

	// The flag package stops at the first argument, so options after the URL
	// need another pass.
	for {
		if err := fs.Parse(args); err != nil {
			return o, parseError(err)
		}
		if fs.NArg() == 0 {
			break
		}
		if o.url != "" {
			fmt.Fprintln(errOut, "add takes one URL; put quotes around values that contain spaces")
			return o, errUsage
		}
		o.url, args = fs.Arg(0), fs.Args()[1:]
	}

	if o.url == "" && o.file == "" && o.jobID == "" {
		fs.Usage()
		return o, errUsage
	}
	if o.jobID != "" && (o.url != "" || o.title != "" || o.company != "" || o.location != "") {
		fmt.Fprintln(errOut, "--job can only be combined with --file")
		return o, errUsage
	}
	return o, nil
}

func add(ctx context.Context, o addOptions, f fetcher, repo job.Repository, in io.Reader, out io.Writer) error {
	p := newPrompter(ctx, in, out)

	if o.jobID != "" {
		j, err := repo.FindByIDPrefix(ctx, o.jobID)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "%s\n%s\n", describe(j), style.For(out).Dim(job.Printable(j.URL)))
		text, err := description(o.file, p)
		if err != nil {
			return err
		}
		if j, err = repo.SetDescription(ctx, j.ID, text); err != nil {
			return err
		}
		warnIfShort(out, text)
		fmt.Fprintln(out, style.For(out).Green("Saved the description for "+shortID(j)+"."))
		return nil
	}

	if o.url != "" {
		u, err := source.NormalizeURL(o.url)
		if err != nil {
			return err
		}
		o.url = u
	}

	var j *job.Job
	if o.file == "" {
		var err error
		j, err = f.Fetch(ctx, o.url)
		switch {
		case errors.Is(err, source.ErrManual):
			fmt.Fprintf(out, "%s.\n", job.Printable(err.Error()))
		case err != nil:
			return err
		}
		if j != nil {
			j.Prepare()
			if j.DescriptionStatus != job.DescriptionFull {
				fmt.Fprintln(out, style.For(out).Yellow("The page only gave part of the description."))
				text, err := p.paste()
				if err != nil {
					return err
				}
				j.Description, j.DescriptionIsManual = text, true
			}
		}
	}
	if j == nil {
		var err error
		if j, err = manualJob(o, p); err != nil {
			return err
		}
	}
	override(&j.Title, o.title)
	override(&j.Company, o.company)
	override(&j.Location, o.location)

	res, err := repo.Save(ctx, j)
	if err != nil {
		return fmt.Errorf("save job: %w", err)
	}
	if j.DescriptionIsManual {
		warnIfShort(out, j.Description)
	}
	verb := map[job.SaveResult]string{
		job.Created: "Added", job.Updated: "Updated", job.Unchanged: "Already saved",
	}[res]
	fmt.Fprintf(out, "%s %s  %s\n", style.For(out).Green(verb), shortID(j), describe(j))
	if j.PossibleDuplicateOf != nil {
		fmt.Fprintln(out, style.For(out).Yellow("This may be the same job as "+j.PossibleDuplicateOf.String()[:8]+"."))
	}
	return nil
}

func manualJob(o addOptions, p *prompter) (*job.Job, error) {
	j := &job.Job{Title: o.title, Company: o.company, Location: o.location, DescriptionIsManual: true}
	if o.file == "" {
		for _, x := range []struct {
			label string
			value *string
		}{{"Job title", &j.Title}, {"Company", &j.Company}} {
			if *x.value == "" {
				v, err := p.line(x.label)
				if err != nil {
					return nil, err
				}
				*x.value = v
			}
		}
	}
	text, err := description(o.file, p)
	if err != nil {
		return nil, err
	}
	j.Description = text
	if j.Title == "" {
		// Files usually start with the job title.
		first, _, _ := strings.Cut(text, "\n")
		j.Title = truncate(strings.TrimSpace(first), 200)
	}
	if o.url != "" {
		j.Source, j.ExternalID, j.URL, j.ApplyURL = "url", o.url, o.url, o.url
	} else {
		sum := sha256.Sum256([]byte(text))
		j.Source, j.ExternalID = "file", hex.EncodeToString(sum[:])
	}
	return j, nil
}

func description(file string, p *prompter) (string, error) {
	if file == "" {
		return p.paste()
	}
	fh, err := os.Open(file)
	if err != nil {
		return "", err
	}
	defer fh.Close()
	return readDescription(fh)
}

func readDescription(r io.Reader) (string, error) {
	b, err := io.ReadAll(io.LimitReader(r, maxDescription+1))
	if err != nil {
		return "", err
	}
	if len(b) > maxDescription {
		return "", errors.New("the description is larger than 1 MB")
	}
	if !utf8.Valid(b) {
		return "", errors.New("the file is not plain UTF-8 text; save it as .txt first")
	}
	text := strings.TrimSpace(strings.TrimPrefix(string(b), "\ufeff"))
	if text == "" {
		return "", errors.New("the description is empty")
	}
	return text, nil
}

func warnIfShort(out io.Writer, text string) {
	if utf8.RuneCountInString(text) < shortDescription {
		fmt.Fprintln(out, style.For(out).Yellow("Note: that description is very short. Check that it is the full text."))
	}
}

func override(dst *string, v string) {
	if v != "" {
		*dst = v
	}
}

func truncate(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}
