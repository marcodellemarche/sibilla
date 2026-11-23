// Package terminal is the look of the sibilla CLI: the rules of
// docs/design/system.md, in one place because every command and the site
// deploys print the same way.
package terminal

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/term"
)

// The 16 ANSI colors carry the meaning, never our own: the CLI cannot know the
// background of the terminal it runs in, and the user's theme has already made
// those readable.
const (
	reset  = "\x1b[0m"
	bold   = "\x1b[1m"
	dim    = "\x1b[2m"
	red    = "\x1b[31m"
	green  = "\x1b[32m"
	yellow = "\x1b[33m"
	cyan   = "\x1b[36m"
)

// The banner's two mid tones, --sib-ridge-green #639036 and --sib-ridge-blue
// #4a7fb5 of docs/design/tokens.css, both at least 3:1 on black and on white.
const (
	ridgeGreenTruecolor = "\x1b[38;2;99;144;54m"
	ridgeBlueTruecolor  = "\x1b[38;2;74;127;181m"
)

// Env is the part of the environment that decides how the output looks.
type Env struct {
	NoColor   string
	Term      string
	ColorTerm string
	// Locale is the first of LC_ALL, LC_CTYPE and LANG that is set.
	Locale string
}

// FromEnv reads the look from the process environment.
func FromEnv() Env {
	return Env{
		NoColor:   os.Getenv("NO_COLOR"),
		Term:      os.Getenv("TERM"),
		ColorTerm: os.Getenv("COLORTERM"),
		Locale:    firstSet(os.Getenv("LC_ALL"), os.Getenv("LC_CTYPE"), os.Getenv("LANG")),
	}
}

func firstSet(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

// Stream is one of stdout and stderr as the rules see it. Color is decided for
// each on its own, so a redirected table is a plain file while a warning on the
// terminal keeps its yellow.
type Stream struct {
	w         io.Writer
	terminal  bool
	dumb      bool
	color     bool
	truecolor bool
	utf8      bool
}

// NewStream decides the look of one stream. Color is off when the stream is not
// a terminal, when NO_COLOR is set to anything, when TERM is dumb and with
// --json.
func NewStream(w io.Writer, env Env, isTerminal, json bool) Stream {
	color := isTerminal && !json && env.NoColor == "" && env.Term != "dumb"
	return Stream{
		w:         w,
		terminal:  isTerminal,
		dumb:      env.Term == "dumb",
		color:     color,
		truecolor: color && (env.ColorTerm == "truecolor" || env.ColorTerm == "24bit"),
		utf8:      isUTF8(env.Locale),
	}
}

func isUTF8(locale string) bool {
	name := strings.ToLower(locale)
	return strings.Contains(name, "utf-8") || strings.Contains(name, "utf8")
}

// Color says whether this stream carries escape sequences.
func (s Stream) Color() bool { return s.color }

// Terminal says whether this stream is a terminal, which is where the banner and
// the prompts belong.
func (s Stream) Terminal() bool { return s.terminal }

// Spinner says whether the spinner belongs on this stream: a terminal that is
// not dumb and no --json, which leaves stderr to the one document. NO_COLOR
// keeps the spinner, without color.
func (s Stream) Spinner() bool { return s.terminal && !s.dumb }

// UTF8 says whether this stream may use the text glyphs.
func (s Stream) UTF8() bool { return s.utf8 }

// Writer is where this stream writes.
func (s Stream) Writer() io.Writer { return s.w }

func (s Stream) paint(code, text string) string {
	if !s.color || text == "" {
		return text
	}
	return code + text + reset
}

// Bold is a heading, Dim is secondary text.
func (s Stream) Bold(text string) string { return s.paint(bold, text) }
func (s Stream) Dim(text string) string  { return s.paint(dim, text) }

// Red is a failure, Green a success and the live thing, Yellow something to
// look at, Cyan what is on its way and a link.
func (s Stream) Red(text string) string    { return s.paint(red, text) }
func (s Stream) Green(text string) string  { return s.paint(green, text) }
func (s Stream) Yellow(text string) string { return s.paint(yellow, text) }
func (s Stream) Cyan(text string) string   { return s.paint(cyan, text) }

// RidgeGreen and RidgeBlue are the banner's own tones: 24-bit when the terminal
// says it takes them, the ANSI pair otherwise.
func (s Stream) RidgeGreen(text string) string {
	if s.truecolor {
		return s.paint(ridgeGreenTruecolor, text)
	}
	return s.Green(text)
}

// RidgeBlue is the rest of the banner.
func (s Stream) RidgeBlue(text string) string {
	if s.truecolor {
		return s.paint(ridgeBlueTruecolor, text)
	}
	return s.Cyan(text)
}

// Symbols are the glyphs of one state. Every state has a symbol and a word, so
// the output survives a pipe and a reader who sees no color.
type Symbols struct {
	Success string
	Failure string
	Warning string
	Live    string
	Bullet  string
}

// SymbolsFor is the set the locale asks for: text glyphs when it is UTF-8, and
// the ASCII fallbacks otherwise.
func SymbolsFor(utf8 bool) Symbols {
	if utf8 {
		return Symbols{Success: "✓", Failure: "✗", Warning: "!", Live: "●", Bullet: "•"}
	}
	return Symbols{Success: "+", Failure: "x", Warning: "!", Live: "*", Bullet: "-"}
}

// Banner writes Monte Sibilla's ridge: five lines, at most 40 columns, the base
// in the pasture green and the rest in the ridge blue. It is a picture, so it is
// only ever printed on a terminal.
func Banner(w io.Writer, s Stream) error {
	lines := []struct {
		text  string
		color func(string) string
	}{
		{"        /\\", s.RidgeBlue},
		{"       /  \\  /\\", s.RidgeBlue},
		{"      /    \\/  \\_      " + s.Bold(s.RidgeBlue("sibilla")), s.RidgeBlue},
		{"   __/   _       \\__", s.RidgeBlue},
		{"  /_____/ \\_________\\", s.RidgeGreen},
	}
	for _, line := range lines {
		if _, err := fmt.Fprintln(w, line.color(line.text)); err != nil {
			return err
		}
	}
	return nil
}

// Table is the table of the design system: no box drawing, two spaces between
// the columns, a bold header and nothing truncated. Off a terminal the columns
// are the same and only the color is gone, because a program wants --json.
type Table struct {
	Header []string
	Rows   [][]string
	// Paint styles one cell: row -1 is the header. The widths come from the
	// plain text, so a painted cell takes no more room than its word.
	Paint func(row, col int, value string) string
}

// WriteTo writes the table to the stream.
func (t Table) WriteTo(s Stream) error {
	widths := make([]int, len(t.Header))
	for i, cell := range t.Header {
		widths[i] = width(cell)
	}
	for _, row := range t.Rows {
		for i, cell := range row {
			if i < len(widths) && width(cell) > widths[i] {
				widths[i] = width(cell)
			}
		}
	}

	if _, err := io.WriteString(s.w, t.line(t.Header, widths, -1, s)); err != nil {
		return err
	}
	for i, row := range t.Rows {
		if _, err := io.WriteString(s.w, t.line(row, widths, i, s)); err != nil {
			return err
		}
	}
	return nil
}

func (t Table) line(cells []string, widths []int, row int, s Stream) string {
	var b strings.Builder
	for i := range widths {
		cell := ""
		if i < len(cells) {
			cell = clean(cells[i])
		}
		text := cell
		switch {
		case row < 0:
			text = s.Bold(cell)
		case t.Paint != nil:
			text = t.Paint(row, i, cell)
		}
		b.WriteString(text)
		if i < len(widths)-1 {
			b.WriteString(strings.Repeat(" ", widths[i]-width(cell)))
			b.WriteString("  ")
		}
	}
	b.WriteString("\n")
	return b.String()
}

func width(text string) int { return utf8.RuneCountInString(text) }

// clean strips the control characters out of text that came from outside, where
// C0, DEL and C1 are what a terminal reads as a command.
func clean(text string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r < 0x20 && r != '\t':
			return -1
		case r == 0x7f:
			return -1
		case r >= 0x80 && r <= 0x9f:
			return -1
		}
		return r
	}, text)
}

// Terminal is the pair of streams a command writes to.
type Terminal struct {
	Out  Stream
	Err  Stream
	JSON bool
}

// New builds the terminal of the process. With --json stdout is one JSON
// document, so the color goes off and stderr carries no spinner.
func New(out, errOut io.Writer, env Env, json bool) Terminal {
	outTerminal := isTerminal(out)
	errTerminal := isTerminal(errOut)
	return Terminal{
		Out:  NewStream(out, env, outTerminal, json),
		Err:  NewStream(errOut, env, errTerminal, json),
		JSON: json,
	}
}

func isTerminal(w io.Writer) bool {
	file, ok := w.(*os.File)
	return ok && term.IsTerminal(int(file.Fd()))
}

// ErrorJSON is the document an error prints on stderr with --json.
type ErrorJSON struct {
	Error struct {
		Message string `json:"message"`
		Hint    string `json:"hint,omitempty"`
	} `json:"error"`
}

// Error writes an error the way the design system asks: what failed, then what
// to do next, in two lines; one JSON document on stderr with --json. The hint is
// left out when there is none to give.
func (t Terminal) Error(message, hint string) {
	message, hint = clean(message), clean(hint)
	if t.JSON {
		var document ErrorJSON
		document.Error.Message = message
		document.Error.Hint = hint
		WriteJSON(t.Err.w, document)
		return
	}
	fmt.Fprintf(t.Err.w, "%s %s\n", t.Err.Red("error:"), message)
	if hint != "" {
		fmt.Fprintf(t.Err.w, "       %s\n", t.Err.Dim(hint))
	}
}

// WriteJSON writes one document on one line, with the characters a shell reads
// left as they are: a hint names a command with <url> in it.
func WriteJSON(w io.Writer, document any) {
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(document); err != nil {
		fmt.Fprintf(w, `{"error":{"message":"cannot encode the answer"}}`+"\n")
	}
}

// Success writes the symbol of a finished step and its word on stdout, which is
// where the result of a command goes.
func (t Terminal) Success(message string) {
	symbols := SymbolsFor(t.Out.UTF8())
	fmt.Fprintf(t.Out.w, "%s %s\n", t.Out.Green(symbols.Success), clean(message))
}

// Step is a step in progress: a small ridge moving sideways on stderr, one line,
// 0.1 s a frame. Off a terminal, or on TERM=dumb, it prints one plain line when
// it starts and one when it ends, so a CI log reads as a list.
type Step struct {
	t       Terminal
	message string
	stop    chan struct{}
	done    sync.WaitGroup
	spinner bool
	// ended is guarded by its own lock, never held while the spinner stops: the
	// spinner takes the write lock, and waiting for it under that lock would
	// wait forever.
	mu    sync.Mutex
	ended bool
	// write keeps one line of the spinner and the finished line from
	// interleaving.
	write sync.Mutex
}

// Start begins a step. The message is what the step is doing.
func (t Terminal) Start(message string) *Step {
	message = clean(message)
	step := &Step{t: t, message: message}
	step.spinner = t.Err.Spinner() && !t.JSON
	if !step.spinner {
		fmt.Fprintln(t.Err.w, message)
		return step
	}
	step.stop = make(chan struct{})
	step.done.Add(1)
	go step.spin()
	return step
}

func (s *Step) spin() {
	defer s.done.Done()
	frames := framesFor(s.t.Err.UTF8())
	for i := 0; ; i++ {
		select {
		case <-s.stop:
			return
		default:
		}
		s.write.Lock()
		fmt.Fprintf(s.t.Err.w, "\r\x1b[K%s %s", s.t.Err.RidgeGreen(frames[i%len(frames)]), s.message)
		s.write.Unlock()
		select {
		case <-s.stop:
			return
		case <-time.After(frameDuration):
		}
	}
}

// frameDuration is how long a frame of the spinner stays, which a test shrinks to
// catch the moment a step ends while the spinner is writing.
var frameDuration = 100 * time.Millisecond

func framesFor(utf8 bool) []string {
	if utf8 {
		return []string{"▂▅▂▁▁▁", "▁▂▅▂▁▁", "▁▁▂▅▂▁", "▁▁▁▂▅▂", "▂▁▁▁▂▅", "▅▂▁▁▁▂"}
	}
	return []string{`_/\___`, `__/\__`, `___/\_`, `____/\`, `\____/`, `/\____`}
}

func (s *Step) end(symbol string, paint func(string) string, message string) {
	message = clean(message)
	s.mu.Lock()
	if s.ended {
		s.mu.Unlock()
		return
	}
	s.ended = true
	s.mu.Unlock()

	if s.spinner {
		// Stops the goroutine first, with no lock held, so it can take its own
		// and return.
		close(s.stop)
		s.done.Wait()
		s.write.Lock()
		// The erase clears what the spinner left, which is longer than this
		// line whenever the message is shorter.
		fmt.Fprintf(s.t.Err.w, "\r\x1b[K%s %s\n", paint(symbol), message)
		s.write.Unlock()
		return
	}
	s.write.Lock()
	fmt.Fprintln(s.t.Err.w, message)
	s.write.Unlock()
}

// Done ends a step that finished, with the success symbol.
func (s *Step) Done(message string) {
	symbols := SymbolsFor(s.t.Err.UTF8())
	s.end(symbols.Success, s.t.Err.Green, message)
}

// Failed ends a step that failed, with the failure symbol.
func (s *Step) Failed(message string) {
	symbols := SymbolsFor(s.t.Err.UTF8())
	s.end(symbols.Failure, s.t.Err.Red, message)
}
