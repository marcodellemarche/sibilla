package terminal

import (
	"bytes"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestColorIsDecidedPerStream(t *testing.T) {
	cases := []struct {
		name     string
		env      Env
		terminal bool
		json     bool
		want     bool
	}{
		{"a terminal", Env{Term: "xterm-256color"}, true, false, true},
		{"not a terminal", Env{Term: "xterm-256color"}, false, false, false},
		{"NO_COLOR empty", Env{NoColor: "", Term: "xterm"}, true, false, true},
		{"NO_COLOR set", Env{NoColor: "1", Term: "xterm"}, true, false, false},
		{"NO_COLOR set to an empty-looking value", Env{NoColor: "0", Term: "xterm"}, true, false, false},
		{"TERM=dumb", Env{Term: "dumb"}, true, false, false},
		{"--json", Env{Term: "xterm"}, true, true, false},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			var out bytes.Buffer
			stream := NewStream(&out, test.env, test.terminal, test.json)
			if stream.Color() != test.want {
				t.Fatalf("Color() = %v, want %v", stream.Color(), test.want)
			}
			painted := stream.Green("ok")
			if got := strings.Contains(painted, "\x1b["); got != test.want {
				t.Fatalf("Green(%q) = %q, escape sequences: %v, want %v", "ok", painted, got, test.want)
			}
		})
	}
}

func TestStdoutAndStderrAreDecidedOnTheirOwn(t *testing.T) {
	var out, errOut bytes.Buffer
	env := Env{Term: "xterm"}
	// stdout is not a terminal (a redirect), stderr is.
	stream := NewStream(&out, env, false, false)
	if stream.Color() {
		t.Fatal("a redirected stdout has color")
	}
	stream = NewStream(&errOut, env, true, false)
	if !stream.Color() {
		t.Fatal("a terminal stderr has no color")
	}
}

func TestSymbolsFollowTheLocale(t *testing.T) {
	utf8 := SymbolsFor(true)
	if utf8.Success != "✓" || utf8.Failure != "✗" || utf8.Warning != "!" || utf8.Live != "●" || utf8.Bullet != "•" {
		t.Fatalf("the UTF-8 symbols are %+v", utf8)
	}
	ascii := SymbolsFor(false)
	if ascii.Success != "+" || ascii.Failure != "x" || ascii.Warning != "!" || ascii.Live != "*" || ascii.Bullet != "-" {
		t.Fatalf("the ASCII symbols are %+v", ascii)
	}
	for _, locale := range []string{"en_US.UTF-8", "C.utf8", "it_IT.utf-8"} {
		if !NewStream(&bytes.Buffer{}, Env{Locale: locale}, false, false).UTF8() {
			t.Errorf("locale %q is UTF-8 and the stream does not say so", locale)
		}
	}
	for _, locale := range []string{"", "C", "POSIX", "en_US"} {
		if NewStream(&bytes.Buffer{}, Env{Locale: locale}, false, false).UTF8() {
			t.Errorf("locale %q is not UTF-8 and the stream says it is", locale)
		}
	}
}

func TestFromEnvTakesTheFirstLocaleThatIsSet(t *testing.T) {
	t.Setenv("LC_ALL", "")
	t.Setenv("LC_CTYPE", "en_US.UTF-8")
	t.Setenv("LANG", "C")
	if got := FromEnv().Locale; got != "en_US.UTF-8" {
		t.Fatalf("Locale = %q, want LC_CTYPE's", got)
	}
	t.Setenv("LC_ALL", "C")
	if got := FromEnv().Locale; got != "C" {
		t.Fatalf("Locale = %q, want LC_ALL's", got)
	}
}

func TestTruecolorOnlyWhenTheTerminalSaysSo(t *testing.T) {
	var out bytes.Buffer
	stream := NewStream(&out, Env{Term: "xterm", ColorTerm: "truecolor"}, true, false)
	if got := stream.RidgeGreen("x"); got != ridgeGreenTruecolor+"x"+reset {
		t.Fatalf("RidgeGreen = %q, want the 24-bit code", got)
	}
	stream = NewStream(&out, Env{Term: "xterm"}, true, false)
	if got := stream.RidgeGreen("x"); got != green+"x"+reset {
		t.Fatalf("RidgeGreen = %q, want ANSI green", got)
	}
	if got := stream.RidgeBlue("x"); got != cyan+"x"+reset {
		t.Fatalf("RidgeBlue = %q, want ANSI cyan", got)
	}
}

// TestBannerColorsAreTheTokens keeps the two mid tones of the banner equal to
// --sib-ridge-green and --sib-ridge-blue of docs/design/tokens.css.
func TestBannerColorsAreTheTokens(t *testing.T) {
	contents, err := readFile("../../docs/design/tokens.css")
	if err != nil {
		t.Fatalf("read tokens.css: %v", err)
	}
	code := func(name string) string {
		match := regexp.MustCompile(`--sib-` + name + `:\s*#([0-9a-fA-F]{6})`).FindStringSubmatch(contents)
		if match == nil {
			t.Fatalf("tokens.css has no --sib-%s", name)
		}
		hex := strings.ToLower(match[1])
		r, g, b := parseHex(hex[0:2]), parseHex(hex[2:4]), parseHex(hex[4:6])
		return "\x1b[38;2;" + itoa(r) + ";" + itoa(g) + ";" + itoa(b) + "m"
	}
	if got := code("ridge-green"); got != ridgeGreenTruecolor {
		t.Fatalf("the banner's green is %q, --sib-ridge-green is %q", ridgeGreenTruecolor, got)
	}
	if got := code("ridge-blue"); got != ridgeBlueTruecolor {
		t.Fatalf("the banner's blue is %q, --sib-ridge-blue is %q", ridgeBlueTruecolor, got)
	}
}

func TestBannerIsFiveLinesOfAtMostFortyColumns(t *testing.T) {
	var out bytes.Buffer
	if err := Banner(&out, NewStream(&out, Env{}, false, false)); err != nil {
		t.Fatalf("Banner: %v", err)
	}
	lines := strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
	if len(lines) != 5 {
		t.Fatalf("the banner has %d lines, want 5:\n%s", len(lines), out.String())
	}
	for _, line := range lines {
		if len([]rune(line)) > 40 {
			t.Errorf("the banner's line %q is %d columns", line, len([]rune(line)))
		}
	}
	if !strings.Contains(out.String(), "sibilla") {
		t.Fatalf("the banner does not say sibilla:\n%s", out.String())
	}
}

func TestTableColumnsAreTwoSpacesAndNeverTruncated(t *testing.T) {
	var out bytes.Buffer
	table := Table{
		Header: []string{"NAME", "REF", "STATUS", "URL"},
		Rows: [][]string{
			{"notes", "kxwqnbrmtzvphlgdacfe", "healthy", "https://kxwqnbrmtzvphlgdacfe.sibilla.example"},
			{"tasks", "pmvbcrkztlqshdawgxfe", "coming up", "https://pmvbcrkztlqshdawgxfe.sibilla.example"},
		},
	}
	if err := table.WriteTo(NewStream(&out, Env{}, false, false)); err != nil {
		t.Fatalf("WriteTo: %v", err)
	}
	want := "NAME   REF                   STATUS     URL\n" +
		"notes  kxwqnbrmtzvphlgdacfe  healthy    https://kxwqnbrmtzvphlgdacfe.sibilla.example\n" +
		"tasks  pmvbcrkztlqshdawgxfe  coming up  https://pmvbcrkztlqshdawgxfe.sibilla.example\n"
	if out.String() != want {
		t.Fatalf("the table is\n%s\nwant\n%s", out.String(), want)
	}
}

func TestAPaintedCellTakesNoMoreRoomThanItsWord(t *testing.T) {
	var out bytes.Buffer
	stream := NewStream(&out, Env{Term: "xterm"}, true, false)
	table := Table{
		Header: []string{"STATUS"},
		Rows:   [][]string{{"healthy"}, {"coming up"}},
		Paint: func(row, col int, value string) string {
			if row == 0 {
				return stream.Green(value)
			}
			return stream.Cyan(value)
		},
	}
	var plain bytes.Buffer
	plainTable := Table{Header: table.Header, Rows: table.Rows}
	if err := plainTable.WriteTo(NewStream(&plain, Env{}, false, false)); err != nil {
		t.Fatalf("WriteTo: %v", err)
	}
	if err := table.WriteTo(stream); err != nil {
		t.Fatalf("WriteTo: %v", err)
	}
	// The same text once the escape sequences are gone.
	withoutColor := regexp.MustCompile("\x1b\\[[0-9;]*m").ReplaceAllString(out.String(), "")
	if withoutColor != plain.String() {
		t.Fatalf("the painted table is\n%q\nwant\n%q", withoutColor, plain.String())
	}
}

func TestAnErrorIsTwoLines(t *testing.T) {
	var out, errOut bytes.Buffer
	t2 := New(&out, &errOut, Env{}, false)
	t2.Error("the project tasks (pmvbcrkztlqshdawgxfe) is not ready yet", "run sibilla projects to watch it, or wait a minute and try again")
	want := "error: the project tasks (pmvbcrkztlqshdawgxfe) is not ready yet\n" +
		"       run sibilla projects to watch it, or wait a minute and try again\n"
	if errOut.String() != want {
		t.Fatalf("the error is\n%q\nwant\n%q", errOut.String(), want)
	}
	if out.String() != "" {
		t.Fatalf("an error wrote %q on stdout", out.String())
	}
}

func TestAnErrorWithoutAHintIsOneLine(t *testing.T) {
	var out, errOut bytes.Buffer
	New(&out, &errOut, Env{}, false).Error("not signed in", "")
	if got := errOut.String(); got != "error: not signed in\n" {
		t.Fatalf("the error is %q", got)
	}
}

func TestAnErrorUnderJSONIsOneDocument(t *testing.T) {
	var out, errOut bytes.Buffer
	New(&out, &errOut, Env{}, true).Error("not signed in", "run sibilla login --address <url>")
	want := `{"error":{"message":"not signed in","hint":"run sibilla login --address <url>"}}` + "\n"
	if errOut.String() != want {
		t.Fatalf("the error is %q, want %q", errOut.String(), want)
	}
	if out.String() != "" {
		t.Fatalf("an error wrote %q on stdout", out.String())
	}

	errOut.Reset()
	New(&out, &errOut, Env{}, true).Error("not signed in", "")
	if got := errOut.String(); got != `{"error":{"message":"not signed in"}}`+"\n" {
		t.Fatalf("an error without a hint is %q", got)
	}
}

func TestAStepOffATerminalIsTwoPlainLines(t *testing.T) {
	var out, errOut bytes.Buffer
	step := New(&out, &errOut, Env{Term: "xterm"}, false).Start("deploying notes")
	step.Done("notes is live")
	want := "deploying notes\nnotes is live\n"
	if errOut.String() != want {
		t.Fatalf("the step is %q, want %q", errOut.String(), want)
	}
}

func TestAStepUnderJSONHasNoSpinner(t *testing.T) {
	var out, errOut bytes.Buffer
	step := New(&out, &errOut, Env{Term: "xterm"}, true).Start("deploying notes")
	step.Done("notes is live")
	if strings.Contains(errOut.String(), "\r") {
		t.Fatalf("--json wrote a spinner: %q", errOut.String())
	}
}

func TestTheSymbolsComeOutOfASuccess(t *testing.T) {
	var out, errOut bytes.Buffer
	New(&out, &errOut, Env{Locale: "en_US.UTF-8"}, false).Success("signed in as marco@example.com")
	if got := out.String(); got != "✓ signed in as marco@example.com\n" {
		t.Fatalf("the success line is %q", got)
	}
	out.Reset()
	New(&out, &errOut, Env{Locale: "C"}, false).Success("signed in as marco@example.com")
	if got := out.String(); got != "+ signed in as marco@example.com\n" {
		t.Fatalf("the success line is %q", got)
	}
}

func readFile(path string) (string, error) {
	contents, err := os.ReadFile(path)
	return string(contents), err
}

func parseHex(value string) int {
	parsed, err := strconv.ParseInt(value, 16, 32)
	if err != nil {
		return 0
	}
	return int(parsed)
}

func itoa(value int) string { return strconv.Itoa(value) }

func TestControlCharactersNeverReachTheTerminal(t *testing.T) {
	hostile := "\x1b]0;x\x07 a name"
	cases := map[string]func() string{
		"an error": func() string {
			var out, errOut bytes.Buffer
			New(&out, &errOut, Env{}, false).Error(hostile, hostile)
			return errOut.String()
		},
		"a success": func() string {
			var out, errOut bytes.Buffer
			New(&out, &errOut, Env{}, false).Success(hostile)
			return out.String()
		},
		"a table cell": func() string {
			var out bytes.Buffer
			table := Table{Header: []string{"NAME"}, Rows: [][]string{{hostile}}}
			if err := table.WriteTo(NewStream(&out, Env{}, false, false)); err != nil {
				t.Fatalf("WriteTo: %v", err)
			}
			return out.String()
		},
		"a step": func() string {
			var out, errOut bytes.Buffer
			step := New(&out, &errOut, Env{}, false).Start(hostile)
			step.Done(hostile)
			return errOut.String()
		},
	}
	for name, render := range cases {
		t.Run(name, func(t *testing.T) {
			got := render()
			if strings.Contains(got, "\x1b") || strings.Contains(got, "\x07") {
				t.Fatalf("%s carries a control character: %q", name, got)
			}
			if !strings.Contains(got, "a name") {
				t.Fatalf("%s lost the text: %q", name, got)
			}
		})
	}
}

// slowWriter takes its time, so a step ends while the spinner is still writing
// its frame.
type slowWriter struct{}

func (slowWriter) Write(p []byte) (int, error) {
	time.Sleep(200 * time.Microsecond)
	return len(p), nil
}

// TestTwoStepsEndedQuicklyDoNotHang ends steps faster than a frame, with a write
// that takes longer than one: the spinner is always in the middle of a frame when
// a step ends, which is where the deadlock was.
func TestTwoStepsEndedQuicklyDoNotHang(t *testing.T) {
	previous := frameDuration
	frameDuration = 50 * time.Microsecond
	t.Cleanup(func() { frameDuration = previous })

	var out bytes.Buffer
	terminal := New(&out, slowWriter{}, Env{Term: "xterm"}, false)
	// A fake terminal: NewStream's own terminal flag, which is what the spinner
	// asks for.
	terminal.Err = NewStream(slowWriter{}, Env{Term: "xterm"}, true, false)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 500; i++ {
			step := terminal.Start("working on it")
			step.Done("done")
			second := terminal.Start("another one")
			second.Failed("it failed")
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("two steps ended quickly hung")
	}
}

func TestAFinishedStepErasesWhatTheSpinnerLeft(t *testing.T) {
	var out, errOut bytes.Buffer
	terminal := New(&out, &errOut, Env{Term: "xterm"}, false)
	terminal.Err = NewStream(&errOut, Env{Term: "xterm"}, true, false)
	step := terminal.Start("deploying a project with a long name")
	step.Done("live")
	got := errOut.String()
	if !strings.Contains(got, "\r\x1b[K") {
		t.Fatalf("the finished line does not erase the spinner's: %q", got)
	}
	last := got[strings.LastIndex(got, "\r"):]
	if !strings.HasPrefix(last, "\r\x1b[K") {
		t.Fatalf("the last line is %q", last)
	}
}
