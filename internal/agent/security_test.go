package agent

import (
	"slices"
	"testing"

	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"

	"github.com/mbrosenberg/nodekeep/internal/agent/scan"
)

func TestRiskAfterPatches(t *testing.T) {
	const older, same, major = "example.test/photos:2.4.0", "example.test/photos:2.5.0", "example.test/photos:3.0.0"
	library := scan.Finding{ID: "CVE-2099-0001", Package: "library", Score: 9, Library: true}
	packaged := scan.Finding{ID: "CVE-2099-0002", Package: "zlib", Score: 6, Fixed: "2"}
	added := scan.Finding{ID: "CVE-2099-0003", Package: "codec", Score: 10}
	for name, test := range map[string]struct {
		newer newerImage
		after int32 // of the newer image
		want  int32 // of the place with all patches
	}{
		"only the package has a patch":                     {newerImage{}, 0, 45},
		"the newer image still has the one of the package": {newerImage{Image: same, Findings: []scan.Finding{packaged}}, 30, 30},
		"the newer image closes everything":                {newerImage{Image: same, Findings: []scan.Finding{}}, 0, 0},
		"the newer image has one that is new":              {newerImage{Image: same, Findings: []scan.Finding{added}}, 50, 50},
		"nobody has scanned the newer image":               {newerImage{Image: same}, 45, 45},
		"somebody has to choose the newer image":           {newerImage{Image: major, Findings: []scan.Finding{}}, 0, 45},
	} {
		t.Run(name, func(t *testing.T) {
			photos := &target{id: older, image: older, reach: nodekeepv1.Reach_REACH_INTERNET, report: scan.Report{Tool: "apk", Findings: []scan.Finding{library, packaged}}}
			view := &securityView{targets: []*target{photos}, patches: imagePatches(photos, test.newer)}
			view.compare()
			if photos.risk != 45 || photos.patchedRisk != test.want {
				t.Errorf("the risk goes from %d to %d, want 45 and %d", photos.risk, photos.patchedRisk, test.want)
			}
			if photos.update != nil && (photos.update.before != 45 || photos.update.after != test.after) {
				t.Errorf("the update takes it from %d to %d, want 45 and %d", photos.update.before, photos.update.after, test.after)
			}
		})
	}
}

func TestWorstNeedsLook(t *testing.T) {
	const older, same, major = "example.test/photos:2.4.0", "example.test/photos:2.5.0", "example.test/photos:3.0.0"
	library := scan.Finding{ID: "CVE-2099-0001", Package: "library", Score: 9, Library: true}
	packaged := scan.Finding{ID: "CVE-2099-0002", Package: "zlib", Score: 6, Fixed: "2"}
	for name, test := range map[string]struct {
		newer newerImage
		want  bool
	}{
		"only something smaller has a patch":               {newerImage{}, false},
		"a harmless patch closes it":                       {newerImage{Image: same, Findings: []scan.Finding{}}, false},
		"only a new first number closes it":                {newerImage{Image: major, Findings: []scan.Finding{}}, true},
		"only a version in doubt closes it":                {newerImage{Image: same, Findings: []scan.Finding{}, Doubt: "Another signer."}, true},
		"a new first number closes only something smaller": {newerImage{Image: major, Findings: []scan.Finding{library}}, false},
	} {
		photos := &target{id: older, image: older, report: scan.Report{Tool: "apk", Findings: []scan.Finding{library, packaged}}}
		view := &securityView{targets: []*target{photos}, patches: imagePatches(photos, test.newer)}
		view.compare()
		if got := view.worstNeedsLook(view.totals().GetRisk()); got != test.want {
			t.Errorf("%s: %v, want %v", name, got, test.want)
		}
	}
}

// TestNewestIsNotInDoubt checks that nothing in doubt comes along with an update, and that a new
// first number does not come instead of it.
func TestNewestIsNotInDoubt(t *testing.T) {
	const web, worker = "example.test/web:2.4.0", "example.test/worker:1.9.0"
	app := []workload{{name: "photos"}}
	first, again := &target{id: web + " (a)", image: web, imageID: "a", workloads: app}, &target{id: web + " (b)", image: web, imageID: "b", workloads: app}
	other := &target{id: worker, image: worker, imageID: "c", workloads: app}
	for name, test := range map[string]struct {
		newer map[*target]newerImage
		want  []string
	}{
		"no doubt": {map[*target]newerImage{first: {Image: "example.test/web:2.5.0"}, other: {Image: "example.test/worker:1.9.1"}}, []string{web, worker}},
		"one of two images with the same name": {
			map[*target]newerImage{first: {Image: "example.test/web:2.5.0", Doubt: "x"}, again: {Image: "example.test/web:2.5.0"}, other: {Image: "example.test/worker:1.9.1"}}, []string{worker},
		},
		"the other one has a new first number": {map[*target]newerImage{first: {Image: "example.test/web:2.5.0", Doubt: "x"}, other: {Image: "example.test/worker:2.0.0"}}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			shareDoubts(test.newer)
			view := &securityView{}
			for target, image := range test.newer {
				view.patches = append(view.patches, imagePatches(target, image)...)
			}
			var got []string
			for _, item := range view.newest("photos", []string{web, worker}) {
				got = append(got, item.target.image)
			}
			if !slices.Equal(got, test.want) {
				t.Errorf("newest() = %q, want %q", got, test.want)
			}
		})
	}
}

// TestLoweredBy checks that a day names only the patches that explain why the risk is lower.
func TestLoweredBy(t *testing.T) {
	photos, openssl, curl := appliedPatch{"Photos", 78}, appliedPatch{"openssl", 42}, appliedPatch{"curl", 12}
	tests := map[string]struct {
		before, after int32
		patched       []appliedPatch
		want          []string
	}{
		"all that were worse than what is left":      {78, 21, []appliedPatch{openssl, photos, curl}, []string{"openssl", "Photos"}},
		"one that was applied twice":                 {78, 42, []appliedPatch{photos, photos}, []string{"Photos"}},
		"somebody has accepted the worst one":        {78, 31, []appliedPatch{openssl}, nil},
		"one that was found and closed the same day": {42, 21, []appliedPatch{photos, openssl}, []string{"Photos", "openssl"}},
		"the risk is as it was":                      {78, 78, []appliedPatch{curl}, nil},
		"nothing":                                    {78, 21, nil, nil},
	}
	for name, test := range tests {
		if got := (securityDay{Risk: test.after, Patched: test.patched}).loweredBy(test.before); !slices.Equal(got, test.want) {
			t.Errorf("%s: %v, want %v", name, got, test.want)
		}
	}
}
