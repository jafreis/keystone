package discovery

import (
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
)

// TestSelectFetchesBaseMissingFromShallowLocalClone covers a shallow local clone
// that does not hold the destination. The base comes from the full history source,
// and the scratch checkout must be able to fetch it and run Target Determinator.
func TestSelectFetchesBaseMissingFromShallowLocalClone(t *testing.T) {
	fx := newSelectorFixture(t)
	clone := filepath.Join(t.TempDir(), "local")
	if output, err := exec.Command("git", "clone", "--quiet", "--no-local", "--depth=1", "file://"+fx.repo, clone).CombinedOutput(); err != nil {
		t.Fatalf("clone: %v\n%s", err, output)
	}
	// Target Determinator must see the base as a real commit it can check out, then
	// return to head, as the real tool does.
	fx.tdBody = "last=\"\"\nfor last; do :; done\n" +
		"head=$(git rev-parse HEAD)\n" +
		"git checkout --quiet --detach \"$last\"\n" +
		"git checkout --quiet --detach \"$head\"\n" +
		"printf '//cases:direct\\n'\n"
	request := fx.request()
	request.RepositoryDir = clone
	request.HistorySource = &HistorySource{Location: fx.repo}
	manifest, err := Select(t.Context(), request)
	if err != nil {
		t.Fatalf("Select() error = %v", err)
	}
	if manifest.Selection.Mode != "affected" || manifest.Baseline.Outcome != "usable_base" {
		t.Fatalf("selection = %#v, baseline = %#v; a recovered base must allow affected selection", manifest.Selection, manifest.Baseline)
	}
	if want := []string{"//cases:direct"}; !reflect.DeepEqual(manifest.Selection.Labels, want) {
		t.Fatalf("labels = %#v, want %#v", manifest.Selection.Labels, want)
	}
	if !fx.targetDeterminatorRan() {
		t.Fatal("Target Determinator did not run")
	}
}
