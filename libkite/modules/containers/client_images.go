package containers

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/project-starkite/starkite/libkite"
	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"
)

// imageListFn implements client.image_list(all=False) -> list[struct]
func (c *Client) imageListFn(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var all bool
	if err := starlark.UnpackArgs(fn.Name(), args, kwargs, "all?", &all); err != nil {
		return nil, err
	}

	if err := libkite.Check(thread, "containers", "read", "image_list", ""); err != nil {
		return nil, err
	}

	ctx := c.getContext(thread)
	images, err := c.engine.ListImages(ctx, all)
	if err != nil {
		return nil, err
	}

	items := make([]starlark.Value, 0, len(images))
	for _, img := range images {
		tags := make([]starlark.Value, len(img.RepoTags))
		for i, t := range img.RepoTags {
			tags[i] = starlark.String(t)
		}

		digests := make([]starlark.Value, len(img.RepoDigests))
		for i, dg := range img.RepoDigests {
			digests[i] = starlark.String(dg)
		}

		labelsDict := starlark.NewDict(len(img.Labels))
		for k, v := range img.Labels {
			labelsDict.SetKey(starlark.String(k), starlark.String(v))
		}

		items = append(items, starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{
			"id":           starlark.String(img.ID),
			"size":         starlark.MakeInt64(img.Size),
			"created":      starlark.MakeInt64(img.Created),
			"repo_tags":    starlark.NewList(tags),
			"repo_digests": starlark.NewList(digests),
			"labels":       labelsDict,
		}))
	}

	return starlark.NewList(items), nil
}

// imagePullFn implements client.image_pull(image, auth=None) -> None
func (c *Client) imagePullFn(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var (
		image   string
		authVal starlark.Value
	)
	if err := starlark.UnpackArgs(fn.Name(), args, kwargs,
		"image", &image,
		"auth?", &authVal,
	); err != nil {
		return nil, err
	}

	if strings.TrimSpace(image) == "" {
		return nil, fmt.Errorf("containers: image cannot be empty")
	}

	if err := libkite.Check(thread, "containers", "write", "image_pull", image); err != nil {
		return nil, err
	}

	var authEncoded string
	if authVal != nil && authVal != starlark.None {
		if a, ok := authVal.(starlark.String); ok {
			authEncoded = a.GoString()
		} else if d, ok, err := libkite.ValueToDict(authVal); err != nil {
			return nil, fmt.Errorf("containers: auth: %w", err)
		} else if ok {
			m := make(map[string]any, d.Len())
			for _, item := range d.Items() {
				k, kOk := starlark.AsString(item[0])
				v, vOk := starlark.AsString(item[1])
				if !kOk || !vOk {
					return nil, fmt.Errorf("containers: auth dict keys and values must be strings")
				}
				m[k] = v
			}
			data, err := json.Marshal(m)
			if err != nil {
				return nil, fmt.Errorf("containers: marshal auth: %w", err)
			}
			authEncoded = base64.StdEncoding.EncodeToString(data)
		} else {
			return nil, fmt.Errorf("containers: auth must be dict, struct, or string, got %s", authVal.Type())
		}
	}

	if c.isDryRun() {
		return starlark.None, nil
	}

	ctx := c.getContext(thread)
	if err := c.engine.PullImage(ctx, image, authEncoded); err != nil {
		return nil, err
	}

	return starlark.None, nil
}

// imageInspectFn implements client.image_inspect(image) -> AttrDict
func (c *Client) imageInspectFn(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var image string
	if err := starlark.UnpackArgs(fn.Name(), args, kwargs, "image", &image); err != nil {
		return nil, err
	}

	if strings.TrimSpace(image) == "" {
		return nil, fmt.Errorf("containers: image cannot be empty")
	}

	if err := libkite.Check(thread, "containers", "read", "image_inspect", image); err != nil {
		return nil, err
	}

	ctx := c.getContext(thread)
	data, err := c.engine.InspectImage(ctx, image)
	if err != nil {
		return nil, err
	}

	return NewAttrDict(data), nil
}

// imageRemoveFn implements client.image_remove(image, force=False) -> None
func (c *Client) imageRemoveFn(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var (
		image string
		force bool
	)
	if err := starlark.UnpackArgs(fn.Name(), args, kwargs, "image", &image, "force?", &force); err != nil {
		return nil, err
	}

	if strings.TrimSpace(image) == "" {
		return nil, fmt.Errorf("containers: image cannot be empty")
	}

	if err := libkite.Check(thread, "containers", "manage", "image_remove", image); err != nil {
		return nil, err
	}

	if c.isDryRun() {
		return starlark.None, nil
	}

	ctx := c.getContext(thread)
	if err := c.engine.RemoveImage(ctx, image, force); err != nil {
		return nil, err
	}

	return starlark.None, nil
}

// imageBuildFn implements client.image_build(path, tag=None, dockerfile="Dockerfile") -> str
func (c *Client) imageBuildFn(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var (
		pathVal    starlark.Value
		tag        string
		dockerfile = "Dockerfile"
	)
	if err := starlark.UnpackArgs(fn.Name(), args, kwargs, "path", &pathVal, "tag?", &tag, "dockerfile?", &dockerfile); err != nil {
		return nil, err
	}

	dirPath, err := resolvePathString(pathVal)
	if err != nil {
		return nil, fmt.Errorf("containers: %w", err)
	}

	if strings.TrimSpace(dirPath) == "" {
		return nil, fmt.Errorf("containers: build path cannot be empty")
	}

	canonContext := libkite.CanonicalizePath(dirPath)
	if err := libkite.Check(thread, "containers", "write", "image_build", canonContext); err != nil {
		return nil, err
	}
	if err := libkite.Check(thread, "fs", "read", "image_build", canonContext); err != nil {
		return nil, err
	}
	if dockerfile != "" {
		dfPath := dockerfile
		if !filepath.IsAbs(dfPath) {
			dfPath = filepath.Join(dirPath, dfPath)
		}
		canonDf := libkite.CanonicalizePath(dfPath)
		if err := libkite.Check(thread, "fs", "read", "image_build", canonDf); err != nil {
			return nil, err
		}
		rel, relErr := filepath.Rel(canonContext, canonDf)
		if relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return nil, fmt.Errorf("containers: dockerfile %q escapes build context %q", dockerfile, dirPath)
		}
	}

	if c.isDryRun() {
		return starlark.String(""), nil
	}

	ctx := c.getContext(thread)
	logs, err := c.engine.BuildImage(ctx, dirPath, tag, dockerfile)
	if err != nil {
		return nil, err
	}

	return starlark.String(logs), nil
}

// pruneFn implements client.prune(containers=True, volumes=False, images=False) -> struct
func (c *Client) pruneFn(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	pruneContainers := true
	pruneVolumes := false
	pruneImages := false

	if err := starlark.UnpackArgs(fn.Name(), args, kwargs,
		"containers?", &pruneContainers,
		"volumes?", &pruneVolumes,
		"images?", &pruneImages,
	); err != nil {
		return nil, err
	}

	if err := libkite.Check(thread, "containers", "write", "prune", ""); err != nil {
		return nil, err
	}

	if c.isDryRun() {
		return starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{
			"containers_deleted": starlark.NewList(nil),
			"volumes_deleted":    starlark.NewList(nil),
			"images_deleted":     starlark.NewList(nil),
			"space_reclaimed":    starlark.MakeInt(0),
		}), nil
	}

	ctx := c.getContext(thread)
	rep, err := c.engine.Prune(ctx, pruneContainers, pruneVolumes, pruneImages)
	if err != nil {
		return nil, err
	}

	cDeleted := make([]starlark.Value, len(rep.ContainersDeleted))
	for i, id := range rep.ContainersDeleted {
		cDeleted[i] = starlark.String(id)
	}

	vDeleted := make([]starlark.Value, len(rep.VolumesDeleted))
	for i, v := range rep.VolumesDeleted {
		vDeleted[i] = starlark.String(v)
	}

	iDeleted := make([]starlark.Value, len(rep.ImagesDeleted))
	for i, im := range rep.ImagesDeleted {
		iDeleted[i] = starlark.String(im)
	}

	return starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{
		"containers_deleted": starlark.NewList(cDeleted),
		"volumes_deleted":    starlark.NewList(vDeleted),
		"images_deleted":     starlark.NewList(iDeleted),
		"space_reclaimed":    starlark.MakeInt64(rep.SpaceReclaimed),
	}), nil
}
