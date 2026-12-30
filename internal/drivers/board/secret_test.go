package board_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jescarri/electro-bench/internal/jigtest"
)

// give tells the jig a secret, as an agent does that types a password into the board.
func give(j *jigtest.Jig, secrets ...string) {
	j.T.Helper()
	for _, s := range secrets {
		b, err := json.Marshal(map[string]string{"secret": s})
		if err != nil {
			j.T.Fatal(err)
		}
		j.Observe("serial.write", string(b), nil)
	}
}

// saved is the whole timeline file of a run that has ended.
func saved(j *jigtest.Jig, run string) string {
	j.T.Helper()
	b, err := os.ReadFile(filepath.Join(j.DataDir, "runs", run, "timeline.jsonl"))
	if err != nil {
		j.T.Fatal(err)
	}
	return string(b)
}

func startWithBoard(t *testing.T) (*bench, *chip, *jigtest.Jig) {
	t.Helper()
	b := newBench(t)
	mini := b.plug("1-1.1")
	jig := b.start()
	connected(t, jig)
	return b, mini, jig
}

func expectLines(t *testing.T, jig *jigtest.Jig, run string, want ...string) {
	t.Helper()
	if got := lines(jig, run); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("the timeline has %q, want %q", got, want)
	}
}

const eight = "Qx7-Zk9!"

func TestASecretSplitByAPauseIsHidden(t *testing.T) {
	for i := 1; i < len(eight); i++ {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			t.Parallel()
			_, mini, jig := startWithBoard(t)
			j := jig.Take()
			give(j, eight)
			mini.print(t, "pw "+eight[:i])
			jigtest.Eventually(t, "the pause is over", func() bool { return len(lines(jig, j.Run)) == 1 })
			mini.say(t, jig, eight[i:]+" ok\r\n")
			j.Observe("hold.release", "", nil)
			expectLines(t, jig, j.Run, "pw [secret]", "[secret] ok")
		})
	}
	t.Run("twice", func(t *testing.T) {
		t.Parallel()
		_, mini, jig := startWithBoard(t)
		j := jig.Take()
		give(j, eight)
		for i, part := range []string{"pw " + eight[:3], eight[3:5]} {
			mini.print(t, part)
			jigtest.Eventually(t, "the pause is over", func() bool { return len(lines(jig, j.Run)) == i+1 })
		}
		mini.say(t, jig, eight[5:]+" ok\r\n")
		j.Observe("hold.release", "", nil)
		expectLines(t, jig, j.Run, "pw [secret]", "[secret]", "[secret] ok")
	})
}

func TestASecretSplitByTheStartOrEndOfARunIsHidden(t *testing.T) {
	_, mini, jig := startWithBoard(t)
	for i := 1; i < len(eight); i++ {
		// It starts before the run whose secret it is.
		mini.say(t, jig, "pw "+eight[:i])
		j := jig.Take()
		give(j, eight)
		mini.say(t, jig, eight[i:]+" ok\r\n")
		mini.say(t, jig, "end "+eight[:i])
		j.Observe("hold.release", "", nil)
		expectLines(t, jig, j.Run, "[secret] ok", "end [secret]")

		// And it goes on in the next one, which does not know it.
		next := jig.Take()
		mini.say(t, jig, eight[i:]+" ok\r\nagain "+eight+"\r\n")
		next.Observe("hold.release", "", nil)
		expectLines(t, jig, next.Run, "[secret] ok", "again "+eight) // only the rest of what had begun

		// Something else follows instead.
		j = jig.Take()
		give(j, eight)
		mini.say(t, jig, eight[:i])
		j.Observe("hold.release", "", nil)
		next = jig.Take()
		mini.say(t, jig, "~"+eight[i:]+"\r\n")
		next.Observe("hold.release", "", nil)
		expectLines(t, jig, next.Run, "~"+eight[i:])
	}
}

func TestASecretSplitAcrossSeveralRunsIsHidden(t *testing.T) {
	_, mini, jig := startWithBoard(t)
	first := jig.Take()
	give(first, eight)
	mini.say(t, jig, eight[:2])
	first.Observe("hold.release", "", nil)
	mini.say(t, jig, eight[2:4]) // no run
	second := jig.Take()
	mini.say(t, jig, eight[4:6])
	second.Observe("hold.release", "", nil)
	third := jig.Take()
	mini.say(t, jig, eight[6:]+" ok\r\n")
	third.Observe("hold.release", "", nil)
	expectLines(t, jig, second.Run, "[secret]")
	expectLines(t, jig, third.Run, "[secret] ok")
}

func TestASecretSplitByABoardChangeIsHidden(t *testing.T) {
	b, mini, jig := startWithBoard(t)
	j := jig.Take()
	give(j, eight)
	mini.say(t, jig, "pw "+eight[:4])
	b.unplug("1-1.1")
	jigtest.Eventually(t, "the board is gone", func() bool { return !jig.Op("board.status", "").OK })
	bare := b.plug("1-1.2")
	connected(t, jig)
	bare.say(t, jig, eight[4:]+" ok\r\n")
	j.Observe("hold.release", "", nil)
	expectLines(t, jig, j.Run, "pw [secret]", "[secret] ok")
}

func TestASecretSplitByTheLengthLimitIsHidden(t *testing.T) {
	_, mini, jig := startWithBoard(t)
	j := jig.Take()
	long := ""
	for i := 0; len(long) < 1500; i++ {
		long += fmt.Sprintf("(%d)", i)
	}
	give(j, long, eight)
	mini.say(t, jig, strings.Repeat(".", 1000)+long+" ok\r\n")
	for i := range eight { // a line of 1024 bytes ends at each position
		mini.say(t, jig, strings.Repeat(".", 1024-i)+eight+" ok\r\n")
	}
	j.Observe("hold.release", "", nil)
	text := saved(j, j.Run)
	for i := 0; i+4 <= len(eight); i++ {
		if strings.Contains(text, eight[i:i+4]) {
			t.Errorf("the timeline has %q", eight[i:i+4])
		}
	}
	if strings.Contains(text, ")(") {
		t.Error("the timeline has a part of the long secret")
	}
	if n := strings.Count(strings.Join(lines(jig, j.Run), ""), "."); n != 1000+8*1024-(0+1+2+3+4+5+6+7) {
		t.Errorf("%d dots are left", n)
	}
}

func TestSecretsThatOverlapOrContainEachOtherAreHidden(t *testing.T) {
	for _, c := range []struct {
		name, printed, want string
		secrets             []string
	}{
		{"two overlap", "1 abcdefghijkl 2", "1 [secret] 2", []string{"abcdefgh", "efghijkl"}},
		{"in the other order", "1 abcdefghijkl 2", "1 [secret] 2", []string{"efghijkl", "abcdefgh"}},
		{"one contains the other", "1 abcdefgh 2 cdef 3", "1 [secret] 2 [secret] 3", []string{"cdef", "abcdefgh"}},
		{"one overlaps itself", "1 ababab 2", "1 [secret] 2", []string{"abab"}},
		{"two touch", "1 abcdefgh 2", "1 [secret] 2", []string{"abcd", "efgh"}},
		{"one is a word in the mark itself", "1 secret 2", "1 [secret] 2", []string{"secret"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, mini, jig := startWithBoard(t)
			j := jig.Take()
			give(j, c.secrets...)
			mini.say(t, jig, c.printed+"\r\n")
			j.Observe("hold.release", "", nil)
			expectLines(t, jig, j.Run, c.want)
		})
	}
}

func TestASecretWithALineEndIsHidden(t *testing.T) {
	for _, end := range []string{"\n", "\r\n"} {
		_, mini, jig := startWithBoard(t)
		j := jig.Take()
		give(j, "first part\nsecond part")
		mini.say(t, jig, "key first part"+end+"second part ok"+end+"plain"+end)
		j.Observe("hold.release", "", nil)
		expectLines(t, jig, j.Run, "key [secret]", "[secret] ok", "plain")
	}
}

func TestTextWithoutASecretIsNotChanged(t *testing.T) {
	_, mini, jig := startWithBoard(t)
	j := jig.Take()
	give(j, eight, "first part\nsecond part")
	want := []string{"Q", "Qx7-Zk9", "Qx7-Zk9 !", eight[1:], "first par", "second part", "", "tab\tand \x1b[31mred", "é \"quoted\" \\n", strings.Repeat("Qx7-", 100)}
	mini.say(t, jig, strings.Join(want, "\r\n")+"\r\n")
	j.Observe("hold.release", "", nil)
	want = append(want[:6:6], want[7:]...) // an empty line is no event
	expectLines(t, jig, j.Run, want...)
}

func TestASerialWaitDoesNotCutTheLineThatIsBeingPrinted(t *testing.T) {
	_, mini, jig := startWithBoard(t)
	for _, secret := range []string{"", eight} {
		j := jig.Take()
		if secret != "" {
			give(j, secret)
		}
		for _, waiter := range []*jigtest.Jig{j, jig} { // with the hold and without
			mini.say(t, jig, "testfw rea")
			waiter.Observe("serial.wait", `{"pattern":"testfw rea"}`, nil)
			mini.say(t, jig, "dy\r\n")
		}
		j.Observe("hold.release", "", nil)
		expectLines(t, jig, j.Run, "testfw ready", "testfw ready")
	}
}

func TestASerialWaitThatMatchesPartOfASecretHidesItOnTheTimeline(t *testing.T) {
	_, mini, jig := startWithBoard(t)
	j := jig.Take()
	give(j, eight)
	from := position(j)
	mini.say(t, jig, "user joe pw "+eight+" ok\r\n")
	for _, c := range []struct {
		pattern, match string
		groups         []string
		shown          string
		shownGroups    []any
		hidePattern    bool
	}{
		{`pw (\S+)`, "pw " + eight, []string{eight}, "pw [secret]", []any{"[secret]"}, false},
		{`pw (Qx)(\S\S)`, "pw Qx7-", []string{"Qx", "7-"}, "pw [secret]", []any{"[secret]", "[secret]"}, false},
		{`Zk9! (ok)`, "Zk9! ok", []string{"ok"}, "[secret] ok", []any{"ok"}, true},
		{`user (\w+)`, "user joe", []string{"joe"}, "user joe", []any{"joe"}, false},
	} {
		input, _ := json.Marshal(map[string]any{"pattern": c.pattern, "from": from})
		var w waited
		j.Observe("serial.wait", string(input), &w)
		if w.Match != c.match || strings.Join(w.Groups, "|") != strings.Join(c.groups, "|") {
			t.Errorf("%s: the caller got %+v", c.pattern, w)
		}
		var out struct{ Events []timelineEvent }
		j.Observe("run.timeline", `{"limit":1000}`, &out)
		var given, result map[string]any
		for _, e := range out.Events {
			if e.Data["operation"] != "serial.wait" {
				continue
			}
			if e.Type == "operation" {
				given = e.Data["input"].(map[string]any)
			} else {
				result = e.Data["observed"].(map[string]any)
			}
		}
		if result["match"] != c.shown || fmt.Sprint(result["groups"]) != fmt.Sprint(c.shownGroups) || result["position"] != float64(w.Position) {
			t.Errorf("%s: the timeline has %v", c.pattern, result)
		}
		want := c.pattern
		if c.hidePattern {
			want = "[secret]"
		}
		if given["pattern"] != want {
			t.Errorf("the timeline has the pattern %v, want %s", given["pattern"], want)
		}
	}
	// An error does not repeat the pattern either.
	if r := j.Op("serial.wait", `{"pattern":"[Qx7-Zk"}`); r.Status != 400 {
		t.Fatal(r.Body)
	}
	j.Observe("hold.release", "", nil)
	if text := saved(j, j.Run); strings.Contains(text, "Qx7-") || strings.Contains(text, "Zk9!") {
		t.Errorf("part of the secret is on the timeline: %s", text)
	}
}

func TestASerialWaitForASecretThatIsStillBeingPrinted(t *testing.T) {
	_, mini, jig := startWithBoard(t)
	j := jig.Take()
	give(j, eight)
	mini.say(t, jig, "pw "+eight[:5])
	var w waited
	j.Observe("serial.wait", `{"pattern":"pw ...."}`, &w)
	if w.Match != "pw "+eight[:4] {
		t.Fatalf("%+v", w)
	}
	j.Observe("hold.release", "", nil)
	if text := saved(j, j.Run); strings.Contains(text, eight[:4]) {
		t.Errorf("part of the secret is on the timeline: %s", text)
	}
}

func TestASerialWaitForTheRestOfAnEndedRunsSecretHidesIt(t *testing.T) {
	// In the middle of it, right after it, and long after it.
	for _, printed := range []string{eight[3:6], eight[3:], eight[3:] + " ok\r\nmore\r\n"} {
		_, mini, jig := startWithBoard(t)
		j := jig.Take()
		give(j, eight)
		mini.say(t, jig, "pw "+eight[:3])
		j.Observe("hold.release", "", nil)
		next := jig.Take()
		mini.say(t, jig, printed)
		var w waited
		next.Observe("serial.wait", `{"pattern":"-Z(k)","from":0,"timeout_ms":1000}`, &w)
		if !w.Matched || !strings.HasSuffix(w.Match, "Zk") {
			t.Fatalf("the caller got %+v", w)
		}
		next.Observe("hold.release", "", nil)
		for _, l := range strings.Split(saved(jig, next.Run), "\n") {
			if !strings.Contains(l, `"pattern"`) && strings.Contains(l, "Zk") {
				t.Errorf("the rest of the secret is on the timeline: %s", l)
			}
		}
	}
}
