package dfi

import (
	"bufio"
	"errors"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/d-fi/GoFi/types"
)

func TestResolvePreviewURLPrefersDeliveredMedia(t *testing.T) {
	media := []types.MediaType{{TYPE: "preview", HREF: "https://cdn/media.mp3"}}
	if got, err := ResolvePreviewURL("1", media); err != nil || got != "https://cdn/media.mp3" {
		t.Fatalf("got %q, %v", got, err)
	}
	if _, err := ResolvePreviewURL("", []types.MediaType{{TYPE: "preview", HREF: "http://insecure"}}); !errors.Is(err, ErrNoPreview) {
		t.Fatalf("insecure link without id: %v", err)
	}
}

func TestParsePreListenCommand(t *testing.T) {
	cases := map[string][2]any{"p": {0, true}, "P3": {3, true}, "p 12": {12, true}, " p7 ": {7, true}, "1,3": {0, false}, "": {0, false}, "px": {0, false}, "3-5": {0, false}}
	for in, want := range cases {
		i, ok := parsePreListenCommand(in)
		if i != want[0].(int) || ok != want[1].(bool) {
			t.Errorf("%q => %d,%v want %v", in, i, ok, want)
		}
	}
}

type fakePreviewer struct{ log []string }

func (f *fakePreviewer) Play(t types.TrackType) error {
	if t.SNG_ID == "x" {
		return ErrNoPreview
	}
	f.log = append(f.log, "play "+t.SNG_TITLE)
	return nil
}
func (f *fakePreviewer) Stop() { f.log = append(f.log, "stop") }

func tracks() []types.TrackType {
	return []types.TrackType{
		{SongType: types.SongType{SNG_ID: "1", SNG_TITLE: "A"}},
		{SongType: types.SongType{SNG_ID: "x", SNG_TITLE: "B"}},
		{SongType: types.SongType{SNG_ID: "3", SNG_TITLE: "C"}},
	}
}

func TestPromptTracksPreListen(t *testing.T) {
	f := &fakePreviewer{}
	in := bufio.NewReader(strings.NewReader("p3\np 1\np\np9\np2\n1,3\n"))
	got, err := promptTracks(in, tracks(), f)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].SNG_TITLE != "A" || got[1].SNG_TITLE != "C" {
		t.Fatalf("selection: %+v", got)
	}
	want := []string{"play C", "play A", "stop", "stop"}
	if !reflect.DeepEqual(f.log, want) {
		t.Fatalf("log %v want %v", f.log, want)
	}
}

func TestPromptTracksUnchangedWithoutPreListen(t *testing.T) {
	got, _ := promptTracks(bufio.NewReader(strings.NewReader("\n")), tracks(), &fakePreviewer{})
	if len(got) != 3 {
		t.Fatalf("blank = all: %d", len(got))
	}
	got, _ = promptTracks(bufio.NewReader(strings.NewReader("2-3\n")), tracks(), nil)
	if len(got) != 2 || got[0].SNG_TITLE != "B" {
		t.Fatalf("range without previewer: %+v", got)
	}
}

func TestResolvePreviewPlayer(t *testing.T) {
	old := lookPath
	t.Cleanup(func() { lookPath = old })
	lookPath = func(name string) (string, error) {
		if name == "ffplay" {
			return "/usr/bin/ffplay", nil
		}
		return "", errors.New("missing")
	}
	p, ok := resolvePreviewPlayer("")
	if !ok || p.name != "ffplay" || !reflect.DeepEqual(p.args("U"), []string{"-nodisp", "-autoexit", "-loglevel", "quiet", "U"}) {
		t.Fatalf("auto: %v %v", p.name, ok)
	}
	p, _ = resolvePreviewPlayer("mpv --volume=50")
	if p.name != "mpv" || !reflect.DeepEqual(p.args("U"), []string{"--volume=50", "U"}) {
		t.Fatalf("custom append: %v", p.args("U"))
	}
	p, _ = resolvePreviewPlayer("ffplay -ss 5 {url} -nodisp")
	if !reflect.DeepEqual(p.args("U"), []string{"-ss", "5", "U", "-nodisp"}) {
		t.Fatalf("custom placeholder: %v", p.args("U"))
	}
	lookPath = func(string) (string, error) { return "", errors.New("missing") }
	if p, ok := resolvePreviewPlayer(""); runtime.GOOS == "windows" {
		if !ok || p.name != "powershell" {
			t.Fatalf("windows fallback: %v %v", p.name, ok)
		}
	} else if ok {
		t.Fatal("without players the player must be reported as missing")
	}
	if err := (&PreviewPlayer{}).Play("U"); !errors.Is(err, ErrNoPreviewPlayer) {
		t.Fatalf("missing player error: %v", err)
	}
}
