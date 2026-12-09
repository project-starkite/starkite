package k8s

import (
	"archive/tar"
	"bytes"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/vladimirvivien/startype"
	"go.starlark.net/starlark"

	"github.com/project-starkite/starkite/libkite"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/remotecommand"
)

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

// splitPodPath parses a k8s.cp src/dst argument and distinguishes pod:path references
// from Windows drive paths (e.g. C:\dir\file.txt), UNC paths (\\server\share), or local colons.
func splitPodPath(arg string) (podName, remotePath string, isPod bool) {
	if arg == "" || strings.HasPrefix(arg, `\\`) {
		return "", "", false
	}
	if len(arg) >= 2 && isASCIIAlpha(arg[0]) && arg[1] == ':' {
		return "", "", false
	}
	colon := strings.IndexByte(arg, ':')
	if colon <= 0 {
		return "", "", false
	}
	prefix := arg[:colon]
	if strings.ContainsAny(prefix, `/\`) {
		return "", "", false
	}
	return prefix, arg[colon+1:], true
}

// extractFromTarStream pipes a tar stream from streamFn directly into extractTarToLocal
// while draining trailing zero-block padding so remote writers terminate cleanly.
func extractFromTarStream(streamFn func(stdout io.Writer) error, localDst string) (int, int64, error) {
	return extractFromTarStreamWithMode(streamFn, localDst, false)
}

func extractFromTarStreamWithMode(streamFn func(stdout io.Writer) error, localDst string, allowSingleFileDirect bool) (int, int64, error) {
	pr, pw := io.Pipe()
	type extractResult struct {
		files int
		bytes int64
		err   error
	}
	extractCh := make(chan extractResult, 1)
	go func() {
		fc, tb, exErr := extractTarToLocalWithMode(pr, localDst, allowSingleFileDirect)
		if exErr != nil {
			_ = pr.CloseWithError(exErr)
		} else {
			_, _ = io.Copy(io.Discard, pr)
			_ = pr.Close()
		}
		extractCh <- extractResult{files: fc, bytes: tb, err: exErr}
	}()

	streamErr := streamFn(pw)
	if streamErr != nil {
		_ = pw.CloseWithError(streamErr)
	} else {
		_ = pw.Close()
	}

	exRes := <-extractCh
	if streamErr != nil {
		if exRes.err != nil {
			return exRes.files, exRes.bytes, fmt.Errorf("exec: %w (extract: %v)", streamErr, exRes.err)
		}
		return exRes.files, exRes.bytes, fmt.Errorf("exec: %w", streamErr)
	}
	if exRes.err != nil {
		return exRes.files, exRes.bytes, fmt.Errorf("extract: %w", exRes.err)
	}
	return exRes.files, exRes.bytes, nil
}

func cpResult(files int, totalBytes int64, direction, source string, dryRun bool) starlark.Value {
	return newK8sStruct(starlark.StringDict{
		"files":     starlark.MakeInt(files),
		"bytes":     starlark.MakeInt64(totalBytes),
		"direction": starlark.String(direction),
		"dry_run":   starlark.Bool(dryRun),
		"source":    starlark.String(source),
	})
}

// cp copies files between a pod and the local filesystem.
// Signature: k8s.cp(pod, src, dst, namespace="", container="", timeout="")
func (c *K8sClient) cp(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "exec", "exec", c.permResource()); err != nil {
		return nil, err
	}

	var p struct {
		Pod       string `name:"pod" position:"0" required:"true"`
		Src       string `name:"src" position:"1" required:"true"`
		Dst       string `name:"dst" position:"2" required:"true"`
		Namespace string `name:"namespace"`
		Container string `name:"container"`
		Timeout   string `name:"timeout"`
	}
	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}

	ns := c.effectiveNamespace(p.Namespace)

	// Determine direction using Windows/UNC-safe splitPodPath
	srcPod, srcRemotePath, isPodSrc := splitPodPath(p.Src)
	dstPod, dstRemotePath, isPodDst := splitPodPath(p.Dst)

	if isPodSrc && isPodDst {
		return nil, fmt.Errorf("k8s.cp: cannot copy between two pods")
	}

	if isPodSrc {
		if srcPod != p.Pod {
			return nil, fmt.Errorf("k8s.cp: source pod prefix %q does not match target pod %q", srcPod, p.Pod)
		}
		if srcRemotePath == "" {
			return nil, fmt.Errorf("k8s.cp: invalid source format, expected pod:path")
		}
		localDst := libkite.CanonicalizePath(p.Dst)
		if err := libkite.Check(thread, "fs", "write", "cp", localDst); err != nil {
			return nil, err
		}
		if c.config != nil && c.config.DryRun {
			return cpResult(0, 0, "from_pod", "", true), nil
		}

		dstExplicitDir := strings.HasSuffix(p.Dst, "/") || strings.HasSuffix(p.Dst, `\`) || strings.HasSuffix(srcRemotePath, "/")
		if !dstExplicitDir {
			if st, statErr := os.Stat(localDst); statErr == nil && st.IsDir() {
				dstExplicitDir = true
			}
		}

		clientset, err := c.getClientset()
		if err != nil {
			return nil, fmt.Errorf("k8s.cp: %w", err)
		}

		ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
		if err != nil {
			return nil, fmt.Errorf("k8s.cp: %w", err)
		}
		defer cancel()

		cleanRemote := path.Clean(srcRemotePath)
		remoteDir := path.Dir(cleanRemote)
		remoteBase := path.Base(cleanRemote)
		cmd := []string{"tar", "cf", "-", "-C", remoteDir, remoteBase}

		execOpts := &corev1.PodExecOptions{
			Command: cmd,
			Stdout:  true,
			Stderr:  true,
		}
		if p.Container != "" {
			execOpts.Container = p.Container
		}

		req := clientset.CoreV1().RESTClient().Post().
			Resource("pods").Name(p.Pod).Namespace(ns).
			SubResource("exec").
			VersionedParams(execOpts, scheme.ParameterCodec)

		exec, err := c.newRemoteExecutor(http.MethodPost, req.URL())
		if err != nil {
			return nil, fmt.Errorf("k8s.cp: %w", err)
		}

		var stderr bytes.Buffer
		count, totalBytes, err := extractFromTarStreamWithMode(func(stdout io.Writer) error {
			return exec.StreamWithContext(ctx, remotecommand.StreamOptions{
				Stdout: stdout,
				Stderr: &stderr,
			})
		}, localDst, !dstExplicitDir)
		if err != nil {
			if stderr.Len() > 0 {
				return nil, fmt.Errorf("k8s.cp: %w (%s)", err, stderr.String())
			}
			return nil, fmt.Errorf("k8s.cp: %w", err)
		}

		return cpResult(count, totalBytes, "from_pod", "", false), nil
	}

	if isPodDst {
		if dstPod != p.Pod {
			return nil, fmt.Errorf("k8s.cp: destination pod prefix %q does not match target pod %q", dstPod, p.Pod)
		}
		if dstRemotePath == "" {
			return nil, fmt.Errorf("k8s.cp: invalid destination format, expected pod:path")
		}
		localSrc := libkite.CanonicalizePath(p.Src)
		if err := libkite.Check(thread, "fs", "read", "cp", localSrc); err != nil {
			return nil, err
		}
		srcInfo, err := os.Stat(localSrc)
		if err != nil {
			return nil, fmt.Errorf("k8s.cp: local source: %w", err)
		}
		if c.config != nil && c.config.DryRun {
			return cpResult(0, 0, "to_pod", p.Src, true), nil
		}

		clientset, err := c.getClientset()
		if err != nil {
			return nil, fmt.Errorf("k8s.cp: %w", err)
		}

		ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
		if err != nil {
			return nil, fmt.Errorf("k8s.cp: %w", err)
		}
		defer cancel()

		cleanRemote := path.Clean(dstRemotePath)
		tarDestDir := cleanRemote
		singleFileRename := ""
		if !srcInfo.IsDir() && !strings.HasSuffix(dstRemotePath, "/") && cleanRemote != "/" && cleanRemote != "." {
			tarDestDir = path.Dir(cleanRemote)
			singleFileRename = path.Base(cleanRemote)
		}
		cmd := []string{"tar", "xf", "-", "-C", tarDestDir}

		execOpts := &corev1.PodExecOptions{
			Command: cmd,
			Stdin:   true,
			Stdout:  true,
			Stderr:  true,
		}
		if p.Container != "" {
			execOpts.Container = p.Container
		}

		req := clientset.CoreV1().RESTClient().Post().
			Resource("pods").Name(p.Pod).Namespace(ns).
			SubResource("exec").
			VersionedParams(execOpts, scheme.ParameterCodec)

		exec, err := c.newRemoteExecutor(http.MethodPost, req.URL())
		if err != nil {
			return nil, fmt.Errorf("k8s.cp: %w", err)
		}

		pr, pw := io.Pipe()
		type packResult struct {
			files int
			bytes int64
			err   error
		}
		packCh := make(chan packResult, 1)
		go func() {
			fc, tb, packErr := packLocalToTarNamed(localSrc, singleFileRename, pw)
			if packErr != nil {
				_ = pw.CloseWithError(packErr)
			} else {
				_ = pw.Close()
			}
			packCh <- packResult{files: fc, bytes: tb, err: packErr}
		}()

		var stdout, stderr bytes.Buffer
		err = exec.StreamWithContext(ctx, remotecommand.StreamOptions{
			Stdin:  pr,
			Stdout: &stdout,
			Stderr: &stderr,
		})
		_ = pr.Close()
		packRes := <-packCh
		if err != nil {
			if packRes.err != nil {
				return nil, fmt.Errorf("k8s.cp: exec upload: %w (pack: %v; stderr: %s)", err, packRes.err, stderr.String())
			}
			return nil, fmt.Errorf("k8s.cp: exec upload: %w (%s)", err, stderr.String())
		}
		if packRes.err != nil {
			return nil, fmt.Errorf("k8s.cp: pack upload: %w", packRes.err)
		}

		return cpResult(packRes.files, packRes.bytes, "to_pod", p.Src, false), nil
	}

	return nil, fmt.Errorf("k8s.cp: source or destination must reference a pod (use pod:path format)")
}

func validateExtractTarget(dstClean, targetPath string) error {
	canonTarget := libkite.CanonicalizePath(targetPath)
	if canonTarget != dstClean && !strings.HasPrefix(canonTarget, dstClean+string(filepath.Separator)) {
		return fmt.Errorf("insecure symlink path escaping destination: %q", targetPath)
	}
	if lstat, err := os.Lstat(targetPath); err == nil && lstat.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing to extract over symlink %q", targetPath)
	}
	return nil
}

// extractTarToLocal safely extracts a tar stream into localDst, preventing tar-slip attacks.
func extractTarToLocal(r io.Reader, localDst string) (int, int64, error) {
	return extractTarToLocalWithMode(r, localDst, false)
}

func extractTarToLocalWithMode(r io.Reader, localDst string, allowSingleFileDirect bool) (int, int64, error) {
	tr := tar.NewReader(r)
	count := 0
	var totalBytes int64

	dstClean := libkite.CanonicalizePath(localDst)
	wroteSingleDirect := false
	wroteDirEntry := false

	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return count, totalBytes, fmt.Errorf("reading tar stream: %w", err)
		}

		cleanName := filepath.Clean(hdr.Name)
		if cleanName == "." || cleanName == "/" {
			continue
		}
		if strings.HasPrefix(cleanName, "..") || filepath.IsAbs(cleanName) {
			return count, totalBytes, fmt.Errorf("insecure path in tar archive: %q", hdr.Name)
		}

		if wroteSingleDirect {
			return count, totalBytes, fmt.Errorf("cannot extract multiple tar entries into single file %q", localDst)
		}

		// When downloading a single regular file to a non-directory path, write directly to dstClean.
		if allowSingleFileDirect && !wroteDirEntry && (hdr.Typeflag == tar.TypeReg || hdr.Typeflag == tar.TypeRegA) {
			parentDir := filepath.Dir(dstClean)
			canonParent := libkite.CanonicalizePath(parentDir)
			if err := validateExtractTarget(canonParent, dstClean); err != nil {
				return count, totalBytes, err
			}
			if err := os.MkdirAll(parentDir, 0755); err != nil {
				return count, totalBytes, fmt.Errorf("creating parent directory for %q: %w", dstClean, err)
			}
			canonParent = libkite.CanonicalizePath(parentDir)
			if err := validateExtractTarget(canonParent, dstClean); err != nil {
				return count, totalBytes, err
			}
			perm := hdr.FileInfo().Mode().Perm()
			if perm == 0 {
				perm = 0644
			}
			f, err := os.OpenFile(dstClean, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
			if err != nil {
				return count, totalBytes, fmt.Errorf("creating destination file %q: %w", dstClean, err)
			}
			written, copyErr := io.Copy(f, tr)
			f.Close()
			if copyErr != nil {
				return count, totalBytes, fmt.Errorf("writing destination file %q: %w", dstClean, copyErr)
			}
			count++
			totalBytes += written
			wroteSingleDirect = true
			continue
		}

		wroteDirEntry = true

		targetPath := filepath.Join(dstClean, cleanName)
		rel, err := filepath.Rel(dstClean, targetPath)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return count, totalBytes, fmt.Errorf("insecure path escaping destination: %q", hdr.Name)
		}

		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := validateExtractTarget(dstClean, targetPath); err != nil {
				return count, totalBytes, err
			}
			if err := os.MkdirAll(targetPath, 0755); err != nil {
				return count, totalBytes, fmt.Errorf("creating directory %q: %w", targetPath, err)
			}
			if err := validateExtractTarget(dstClean, targetPath); err != nil {
				return count, totalBytes, err
			}
		case tar.TypeReg, tar.TypeRegA:
			parentDir := filepath.Dir(targetPath)
			if err := validateExtractTarget(dstClean, parentDir); err != nil {
				return count, totalBytes, err
			}
			if err := os.MkdirAll(parentDir, 0755); err != nil {
				return count, totalBytes, fmt.Errorf("creating parent directory for %q: %w", targetPath, err)
			}
			if err := validateExtractTarget(dstClean, targetPath); err != nil {
				return count, totalBytes, err
			}
			perm := hdr.FileInfo().Mode().Perm()
			if perm == 0 {
				perm = 0644
			}
			f, err := os.OpenFile(targetPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
			if err != nil {
				return count, totalBytes, fmt.Errorf("creating destination file %q: %w", targetPath, err)
			}
			written, err := io.Copy(f, tr)
			f.Close()
			if err != nil {
				return count, totalBytes, fmt.Errorf("writing destination file %q: %w", targetPath, err)
			}
			count++
			totalBytes += written
		case tar.TypeSymlink, tar.TypeLink:
			cleanLink := filepath.ToSlash(filepath.Clean(hdr.Linkname))
			if filepath.IsAbs(hdr.Linkname) || cleanLink == ".." || strings.HasPrefix(cleanLink, "../") || strings.Contains(cleanLink, "/../") {
				return count, totalBytes, fmt.Errorf("insecure link in tar archive: %q -> %q", hdr.Name, hdr.Linkname)
			}
		}
	}
	return count, totalBytes, nil
}

// packLocalToTar streams the local file or directory at localSrc into pw as a tar archive.
func packLocalToTar(localSrc string, pw *io.PipeWriter) (int, int64, error) {
	return packLocalToTarNamed(localSrc, "", pw)
}

func packLocalToTarNamed(localSrc, targetFileName string, pw *io.PipeWriter) (int, int64, error) {
	tw := tar.NewWriter(pw)
	srcClean := filepath.Clean(localSrc)

	fi, err := os.Stat(srcClean)
	if err != nil {
		return 0, 0, fmt.Errorf("stat local source %q: %w", srcClean, err)
	}

	count := 0
	var totalBytes int64

	if !fi.IsDir() {
		hdr, err := tar.FileInfoHeader(fi, "")
		if err != nil {
			return 0, 0, err
		}
		if targetFileName != "" {
			hdr.Name = targetFileName
		} else {
			hdr.Name = filepath.Base(srcClean)
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return 0, 0, err
		}
		f, err := os.Open(srcClean)
		if err != nil {
			return 0, 0, err
		}
		written, copyErr := io.Copy(tw, f)
		f.Close()
		if copyErr != nil {
			return 0, 0, copyErr
		}
		count++
		totalBytes += written
	} else {
		walkErr := filepath.Walk(srcClean, func(p string, info os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(srcClean, p)
			if err != nil {
				return err
			}
			if rel == "." {
				return nil
			}
			hdr, err := tar.FileInfoHeader(info, "")
			if err != nil {
				return err
			}
			hdr.Name = filepath.ToSlash(rel)
			if err := tw.WriteHeader(hdr); err != nil {
				return err
			}
			if info.Mode().IsRegular() {
				f, err := os.Open(p)
				if err != nil {
					return err
				}
				written, copyErr := io.Copy(tw, f)
				f.Close()
				if copyErr != nil {
					return copyErr
				}
				count++
				totalBytes += written
			}
			return nil
		})
		if walkErr != nil {
			return count, totalBytes, walkErr
		}
	}

	if err := tw.Close(); err != nil {
		return count, totalBytes, err
	}
	return count, totalBytes, nil
}
