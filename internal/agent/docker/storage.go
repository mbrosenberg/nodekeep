package docker

import (
	"cmp"
	"context"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/host"
)

// validName matches the names of volumes and containers, which become a part of paths.
var validName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,254}$`)

// Image is an image on this node.
type Image struct {
	ID string
	// Names are such as "ghcr.io/example/photos:2.4.1". An image that a newer one has
	// replaced has none.
	Names []string
	// Digests are such as "ghcr.io/example/photos@sha256:...", also without a name.
	Digests   []string
	CreatedAt time.Time
	Size      uint64
	// Own is how much space would be free without it. The rest belongs to other images too.
	Own uint64
}

// Volume keeps data of containers.
type Volume struct {
	Name string
	// Project is the project of Docker Compose that has made it.
	Project string
	// Folder is where its files are on this node. Empty if they are somewhere else, or in a folder
	// that the options name, which can also belong to others.
	Folder string
	// Device is the folder or the disk that the volume shows, if its options name one.
	Device string
	// Kept is where the engine keeps the files itself if the volume has no options.
	Kept string
	// Driver and Options say how the engine reaches the files. The options can have a password in them.
	Driver          string
	Options, Labels map[string]string
}

// Moved reports whether Nodekeep has brought the files of the volume to another folder, which
// Device names.
func (v Volume) Moved() bool { return v.Folder != "" && v.Device != "" }

// Remote reports whether another computer has the files, and offers them with NFS.
func (v Volume) Remote() bool {
	return v.Driver == "local" && strings.HasPrefix(v.Options["type"], "nfs")
}

// ImageIDs returns the IDs of the images on this node.
func (c *Client) ImageIDs(ctx context.Context) ([]string, error) {
	var images []struct {
		ID string `json:"Id"`
	}
	err := c.getJSON(ctx, "/images/json", nil, &images)
	ids := make([]string, 0, len(images))
	for _, image := range images {
		ids = append(ids, image.ID)
	}
	return ids, err
}

// Images returns the images on this node, the largest first, and how much space they need together.
func (c *Client) Images(ctx context.Context) ([]Image, uint64, error) {
	var usage struct {
		LayersSize int64
		Images     []struct {
			ID               string `json:"Id"`
			RepoTags         []string
			RepoDigests      []string
			Created          int64
			Size, SharedSize int64
		}
	}
	if err := c.usage(ctx, "image", &usage); err != nil {
		return nil, 0, err
	}
	images := make([]Image, 0, len(usage.Images))
	for _, item := range usage.Images {
		size, shared := max(0, item.Size), max(0, item.SharedSize)
		images = append(images, Image{
			ID: item.ID, CreatedAt: time.Unix(item.Created, 0), Size: uint64(size), Own: uint64(max(0, size-shared)),
			Digests: slices.DeleteFunc(item.RepoDigests, func(name string) bool { return name == "<none>@<none>" }),
			Names:   slices.DeleteFunc(item.RepoTags, func(name string) bool { return name == "<none>:<none>" }),
		})
	}
	slices.SortFunc(images, func(a, b Image) int { return cmp.Compare(b.Size, a.Size) })
	return images, uint64(max(0, usage.LayersSize)), nil
}

// ImageDetail is what an image says about itself.
type ImageDetail struct {
	User string
	// Architecture is for which processors it is made, such as "arm64". An image can say anything.
	Architecture string
	// Digests are those with which registries know it, such as "sha256:...". Names have them
	// with their repository, such as "ghcr.io/example/photos@sha256:...". An image that was built
	// here, and that no registry has, has none.
	Digests, Names []string
}

// Image returns an image on this node by its name or its ID.
func (c *Client) Image(ctx context.Context, name string) (ImageDetail, error) {
	var image struct {
		ID           string `json:"Id"`
		RepoDigests  []string
		Architecture string
		Config       struct{ User string }
	}
	if err := c.getJSON(ctx, "/images/"+name+"/json", nil, &image); err != nil {
		return ImageDetail{}, err
	}
	detail := ImageDetail{User: image.Config.User, Architecture: image.Architecture, Digests: digestsOf(image.RepoDigests), Names: image.RepoDigests}
	// Where containerd stores the images, each one has its own ID as a digest, also without a registry.
	if len(detail.Digests) == 1 && detail.Digests[0] == image.ID {
		local, err := c.builtHere(ctx, name)
		if err != nil {
			return ImageDetail{}, err
		}
		if local {
			detail.Digests, detail.Names = nil, nil
		}
	}
	return detail, nil
}

// BuiltHere reports whether an image was built on this node, and is in no registry.
func (c *Client) BuiltHere(ctx context.Context, image Image) (bool, error) {
	if len(image.Digests) == 0 {
		return true, nil
	}
	// Where containerd stores the images, each one has its own ID as a digest, also without a registry.
	if slices.ContainsFunc(image.Digests, func(name string) bool { return !strings.HasSuffix(name, "@"+image.ID) }) {
		return false, nil
	}
	return c.builtHere(ctx, image.ID)
}

// builtHere reports whether an image was built on this node, and is in no registry. An older engine
// does not know that, so the answer is no.
func (c *Client) builtHere(ctx context.Context, name string) (bool, error) {
	resp, err := send(ctx, c.http, http.MethodGet, originVersion+"/images/"+name+"/json", nil, nil)
	if err == nil && resp.StatusCode == http.StatusBadRequest {
		return false, resp.Body.Close()
	}
	if resp, err = accepted(resp, err); err != nil {
		return false, err
	}
	defer resp.Body.Close()
	var image struct {
		Identity struct{ Build, Pull []struct{} }
	}
	err = decode(resp, &image)
	return len(image.Identity.Build) > 0 && len(image.Identity.Pull) == 0, err
}

type volume struct {
	Name, Driver, Mountpoint string
	Labels, Options          map[string]string
}

// read makes something useful of the answer. root is where the files of the node are.
func (v volume) read(root string) Volume {
	result := Volume{Name: v.Name, Project: v.Labels["com.docker.compose.project"], Driver: v.Driver, Options: v.Options, Labels: v.Labels}
	if v.Driver != "local" {
		return result
	}
	result.Kept = v.Mountpoint
	if len(v.Options) == 0 {
		result.Folder = v.Mountpoint
	} else if filepath.IsAbs(v.Options["device"]) {
		result.Device = filepath.Clean(v.Options["device"])
		if v.Options["o"] == "bind" && filepath.Base(filepath.Dir(result.Device)) == host.VolumesFolder {
			result.Folder = filepath.Join(root, result.Device)
		}
	}
	return result
}

// Volumes returns the volumes on this node by name.
func (c *Client) Volumes(ctx context.Context) ([]Volume, error) {
	var list struct{ Volumes []volume }
	if err := c.getJSON(ctx, "/volumes", nil, &list); err != nil {
		return nil, err
	}
	volumes := make([]Volume, 0, len(list.Volumes))
	for _, item := range list.Volumes {
		volumes = append(volumes, item.read(c.Root))
	}
	slices.SortFunc(volumes, func(a, b Volume) int { return strings.Compare(a.Name, b.Name) })
	return volumes, nil
}

// VolumeSizes returns the bytes in the volumes by name. It takes a while if they have many
// files, because the engine counts them all.
func (c *Client) VolumeSizes(ctx context.Context) (map[string]uint64, error) {
	var usage struct {
		Volumes []struct {
			Name      string
			UsageData struct{ Size int64 }
		}
	}
	if err := c.usage(ctx, "volume", &usage); err != nil {
		return nil, err
	}
	sizes := map[string]uint64{}
	for _, item := range usage.Volumes {
		sizes[item.Name] = uint64(max(0, item.UsageData.Size))
	}
	return sizes, nil
}

// LayersSize returns how much space all images need together.
func (c *Client) LayersSize(ctx context.Context) (uint64, error) {
	var usage struct{ LayersSize int64 }
	err := c.usage(ctx, "image", &usage)
	return uint64(max(0, usage.LayersSize)), err
}

// Volume returns a volume.
func (c *Client) Volume(ctx context.Context, name string) (Volume, error) {
	if !validName.MatchString(name) {
		return Volume{}, ErrNotFound
	}
	var item volume
	err := c.getJSON(ctx, "/volumes/"+name, nil, &item)
	return item.read(c.Root), err
}

// usage asks for the use of the disk.
func (c *Client) usage(ctx context.Context, kind string, target any) error {
	resp, err := accepted(send(ctx, c.slow, http.MethodGet, "/system/df", url.Values{"type": {kind}}, nil))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return decode(resp, target)
}

// RemoveImage removes an image with all its names. The engine refuses it if a container
// uses it.
func (c *Client) RemoveImage(ctx context.Context, id string) error {
	if !validImageID.MatchString(id) {
		return ErrInvalidID
	}
	var image struct{ RepoTags []string }
	if err := c.getJSON(ctx, "/images/"+id+"/json", nil, &image); err != nil {
		return err
	}
	// The image itself goes with the last of its names.
	names := image.RepoTags
	if len(names) == 0 {
		names = []string{id}
	}
	for _, name := range names {
		if err := c.do(ctx, http.MethodDelete, "/images/"+name, nil, nil); err != nil {
			return err
		}
	}
	return nil
}

// EnsureVolume creates a volume unless it exists. Its files are in a folder of the node, or where
// the engine keeps them if that is empty.
func (c *Client) EnsureVolume(ctx context.Context, name, folder string, labels map[string]string) error {
	return c.EnsureVolumeWith(ctx, name, FolderOptions(folder), labels)
}

// EnsureVolumeWith is EnsureVolume with any options of the driver that is a part of the engine.
func (c *Client) EnsureVolumeWith(ctx context.Context, name string, options, labels map[string]string) error {
	if !validName.MatchString(name) {
		return ErrInvalidID
	}
	return c.do(ctx, http.MethodPost, "/volumes/create", nil, map[string]any{"Name": name, "Labels": labels, "DriverOpts": options})
}

// FolderOptions are the options of the driver with which a volume shows a folder of the node. There
// are none without a folder.
func FolderOptions(folder string) map[string]string {
	if folder == "" {
		return nil
	}
	return map[string]string{"type": "none", "o": "bind", "device": folder}
}

// RemoveVolume deletes a volume with its data. The engine refuses it if a container uses
// it.
func (c *Client) RemoveVolume(ctx context.Context, name string) error {
	if !validName.MatchString(name) {
		return ErrNotFound
	}
	return c.do(ctx, http.MethodDelete, "/volumes/"+name, nil, nil)
}

// Remove removes a container, also if it runs. Its volumes stay.
func (c *Client) Remove(ctx context.Context, id string) error {
	if !validID.MatchString(id) {
		return ErrInvalidID
	}
	return c.do(ctx, http.MethodDelete, "/containers/"+id, url.Values{"force": {"1"}}, nil)
}

// Rename gives a container another name.
func (c *Client) Rename(ctx context.Context, id, name string) error {
	return c.act(ctx, id, "rename", url.Values{"name": {name}})
}
