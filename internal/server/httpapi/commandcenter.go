package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/mbrosenberg/nodekeep/internal/server/telemetry"
)

const imageUpdatePath = "/api/v1/admin/stacks/{name}/image-update"

// What a request may name. Each pattern is at least as strict as the one of the
// host agent, which checks again: nothing here starts with a hyphen, and nothing
// has a character that means something to a shell or in a path.
var (
	scanImage     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/:@-]{0,511}$`)
	scanContainer = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,254}$`)
	serviceName   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
	imageTag      = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,127}$`)
	// releaseVersion matches the tag of a release, such as "v1.2.3".
	releaseVersion = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`)
)

// maxVersionBytes bounds the tag of a release.
const maxVersionBytes = 32

// decode reads the body of a request into value, and reports whether it has the
// form of value. An optional body may be empty. The error of the decoder is not
// passed on: it may quote the body.
func decode(r *http.Request, value any, optional bool) bool {
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		return optional && errors.Is(err, io.EOF)
	}
	// Nothing may follow the object.
	return !decoder.More()
}

// validFilter reports whether every field of a filter that is set has the form
// of what it stands for.
func validFilter(filter telemetry.ScanFilter) bool {
	switch {
	case filter.Image != "" && (!scanImage.MatchString(filter.Image) || strings.Contains(filter.Image, "..")),
		filter.Container != "" && !scanContainer.MatchString(filter.Container),
		filter.Stack != "" && !stackName.MatchString(filter.Stack):
		return false
	}
	return true
}

// scanPosture starts a scan of all images, or of the images of the containers
// that the body names.
func (a *API) scanPosture(w http.ResponseWriter, r *http.Request, u user) error {
	var filter telemetry.ScanFilter
	if !decode(r, &filter, true) || !validFilter(filter) {
		return problem{http.StatusBadRequest, `The body must be empty, or name an image, a container, or a stack, as in {"container":"photos-web"}.`}
	}
	if !filter.Empty() {
		// Only what runs on the host can be scanned, and only that gets a run.
		list, err := a.Telemetry.Containers(r.Context())
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(list.Containers, filter.Matches) {
			return telemetry.ErrNoTarget
		}
	}
	run, _, err := a.Operations.Scan(r.Context(), filter, u.Actor())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, run)
	return nil
}

// imageChange is a request to change the tag of the image of a service.
type imageChange struct {
	Service   string `json:"service"`
	Tag       string `json:"tag"`
	CommitSHA string `json:"commit_sha"`
}

func (c imageChange) valid() bool {
	return serviceName.MatchString(c.Service) && imageTag.MatchString(c.Tag)
}

// reviewImageUpdate shows how a Compose file would change. Nothing changes.
func (a *API) reviewImageUpdate(w http.ResponseWriter, r *http.Request, _ user) error {
	name, err := stackParameter(r)
	if err != nil {
		return err
	}
	change := imageChange{Service: r.URL.Query().Get("service"), Tag: r.URL.Query().Get("tag")}
	if !change.valid() {
		return problem{http.StatusBadRequest, "The parameters service and tag are required. Each consists of up to 128 letters, digits, periods, hyphens, and underscores."}
	}
	review, err := a.Telemetry.ImageUpdate(r.Context(), name, change.Service, change.Tag)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, review)
	return nil
}

// applyImageUpdate commits a change that was reviewed, and applies the stack.
func (a *API) applyImageUpdate(w http.ResponseWriter, r *http.Request, u user) error {
	name, err := stackParameter(r)
	if err != nil {
		return err
	}
	var change imageChange
	if !decode(r, &change, false) || !change.valid() || !commitSHA.MatchString(change.CommitSHA) {
		return problem{http.StatusBadRequest, `The body must be {"service":"<name>","tag":"<tag>","commit_sha":"<full commit hash of the review>"}.`}
	}
	// The same review again: a change that cannot be made gets no run, and what
	// was reviewed must still be what is there.
	review, err := a.Telemetry.ImageUpdate(r.Context(), name, change.Service, change.Tag)
	if err != nil {
		return err
	}
	if review.CommitSHA != change.CommitSHA {
		return &telemetry.ConflictError{Reason: "The configuration has changed since the review. Review the change again."}
	}
	run, _, err := a.Operations.UpdateImage(r.Context(), name, change.Service, change.Tag, change.CommitSHA, u.Actor())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, run)
	return nil
}

// applyFirewall brings the firewall of the host to the state in firewall.yaml.
// The host agent refuses whatever would lock SSH out, and the refusal stays in
// the history.
func (a *API) applyFirewall(w http.ResponseWriter, r *http.Request, u user) error {
	// The body is optional.
	var request struct {
		CommitSHA string `json:"commit_sha"`
	}
	if !decode(r, &request, true) || (request.CommitSHA != "" && !commitSHA.MatchString(request.CommitSHA)) {
		return problem{http.StatusBadRequest, `The body must be empty or {"commit_sha":"<full commit hash of the review>"}.`}
	}
	run, _, err := a.Operations.ApplyFirewall(r.Context(), request.CommitSHA, u.Actor())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, run)
	return nil
}

// applySelfUpgrade upgrades Nodekeep on the host. The version is all that a
// request chooses.
func (a *API) applySelfUpgrade(w http.ResponseWriter, r *http.Request, u user) error {
	var request struct {
		Version string `json:"version"`
	}
	if !decode(r, &request, false) || len(request.Version) > maxVersionBytes || !releaseVersion.MatchString(request.Version) {
		return problem{http.StatusBadRequest, `The body must be {"version":"v1.2.3"}, with the version of a release.`}
	}
	run, _, err := a.Operations.SelfUpgrade(r.Context(), request.Version, u.Actor())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, run)
	return nil
}
