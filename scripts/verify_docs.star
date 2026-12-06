# verify_docs.star - Validates markdown Starlark/YAML code fences and executes non-cluster examples.

def collect_markdown_files():
    files = []
    if fs.exists("README.md"):
        files.append("README.md")

    if fs.exists("docs"):
        for root, _, names in fs.path("docs").walk():
            for name in names:
                if name.endswith(".md"):
                    files.append((root / name).string)

    return sorted(files)

def parse_markdown_blocks(md_files):
    star_blocks = []
    yaml_blocks = []

    for path_str in md_files:
        text = fs.read_text(path_str)
        lines = text.split("\n")
        in_fence = False
        lang = ""
        start_line = 0
        skip_next = False
        skip_block = False
        buf = []

        for idx, line in enumerate(lines):
            line_no = idx + 1
            trimmed = line.strip()
            if not in_fence:
                if trimmed == "<!-- doctest: skip -->":
                    skip_next = True
                    continue
                if trimmed.startswith("```"):
                    lang = trimmed[3:].strip().lower()
                    in_fence = True
                    start_line = line_no
                    skip_block = skip_next
                    skip_next = False
                    buf = []
                elif trimmed != "":
                    skip_next = False
            else:
                if trimmed.startswith("```"):
                    content = "\n".join(buf)
                    if content != "" and not skip_block:
                        if lang in ["python", "starlark", "star"]:
                            star_blocks.append(struct(
                                source = path_str,
                                line = start_line,
                                code = content,
                            ))
                        elif lang in ["yaml", "yml"]:
                            yaml_blocks.append(struct(
                                source = path_str,
                                line = start_line,
                                body = content,
                            ))
                    in_fence = False
                    skip_block = False
                else:
                    buf.append(line)

    return star_blocks, yaml_blocks

def resolve_temp_root():
    for key in ["TMPDIR", "TEMP", "TMP"]:
        val = os.env(key, "")
        if val != "" and fs.exists(val):
            return val
    return "/tmp"

def cleanup_tree(dir_path):
    if not dir_path.exists():
        return
    if not dir_path.is_dir():
        dir_path.remove()
        return
    walked = dir_path.walk()
    for idx in range(len(walked) - 1, -1, -1):
        root, _, files = walked[idx]
        for name in files:
            (root / name).remove()
        root.remove()

def pad_index(n):
    s = str(n)
    if len(s) == 1:
        return "000" + s
    if len(s) == 2:
        return "00" + s
    if len(s) == 3:
        return "0" + s
    return s

def validate_starlark_blocks(kite_bin, tmp_dir, blocks):
    if len(blocks) == 0:
        return

    staging_dir = tmp_dir / "starlark_blocks"
    staging_dir.mkdir(parents=True)

    batch_paths = []
    for i, blk in enumerate(blocks):
        safe_name = blk.source.replace("/", "__").replace("\\", "__").replace(".", "_")
        fname = "%s__%s__L%d.star" % (pad_index(i), safe_name, blk.line)
        out_path = (staging_dir / fname).string
        fs.write_text(out_path, blk.code + "\n")
        batch_paths.append(out_path)

    batch_size = 80
    for start in range(0, len(batch_paths), batch_size):
        chunk = batch_paths[start : start + batch_size]
        res = os.try_exec(kite_bin, ["validate", "--sandbox-enabled=false"] + chunk)
        if not res.ok or res.code != 0:
            fail("Starlark markdown block validation failed:\n%s\n%s" % (res.stdout, res.stderr))

def validate_yaml_blocks(blocks):
    for blk in blocks:
        res = yaml.try_decode_all(blk.body)
        if not res.ok:
            fail("YAML block parse error in %s:%d: %s" % (blk.source, blk.line, res.error))

def run_offline_examples(kite_bin, tmp_dir):
    ex_workdir = tmp_dir / "examples_workdir"
    ex_workdir.mkdir(parents=True)
    cwd_abs = fs.path(".").resolve().string

    runs = [
        ["run", cwd_abs + "/examples/core/hello.star", "--sandbox-enabled=false"],
        ["run", cwd_abs + "/examples/core/args.star", "--sandbox-enabled=false", "--", "payment-service", "-e", "prod", "-r", "3"],
        ["run", cwd_abs + "/examples/core/modules-test.star", "--sandbox-enabled=false"],
        ["run", cwd_abs + "/examples/core/sysinfo.star", "--sandbox-enabled=false"],
        ["run", cwd_abs + "/examples/sandbox/defense-in-depth.star", "--sandbox-enabled=false"],
    ]

    if runtime.platform() != "windows":
        runs.append(["test", cwd_abs + "/examples/core/hello_test.star", "--sandbox-enabled=false", "--env-inherit"])
        runs.append(["test", cwd_abs + "/examples/core/sample_test.star", "--sandbox-enabled=false", "--env-inherit"])

    # Stage opaque-compute.star directly into the isolated working directory so
    # its CWD writes stay confined inside the ephemeral temp dir.
    opaque_src = fs.read_text("examples/sandbox/opaque-compute.star")
    fs.write_text((ex_workdir / "opaque-compute.star").string, opaque_src)
    runs.append(["run", "./opaque-compute.star", "--sandbox-profile=sandbox-path"])

    executed = 0
    for argv in runs:
        res = os.try_exec(kite_bin, argv, cwd=ex_workdir.string)
        if not res.ok or res.code != 0:
            fail("Example execution failed (%s):\nstdout:\n%s\nstderr:\n%s\nerror:\n%s" % (
                argv, res.stdout, res.stderr, res.error))
        executed += 1
    return executed

def main():
    exe_name = "kite.exe" if runtime.platform() == "windows" else "kite"
    kite_path = fs.path("bin") / exe_name
    if not kite_path.exists():
        fail("expected built binary at %s; run 'make kite' first" % kite_path.string)
    kite_bin = kite_path.resolve().string

    md_files = collect_markdown_files()
    if len(md_files) == 0:
        fail("no markdown files discovered under README.md or docs/")

    star_blocks, yaml_blocks = parse_markdown_blocks(md_files)
    tmp_dir = fs.path(resolve_temp_root()) / ("starkite-verify-docs-" + uuid.v4())
    tmp_dir.mkdir(parents=True)

    def _cleanup():
        cleanup_tree(tmp_dir)
    defer(_cleanup)

    validate_starlark_blocks(kite_bin, tmp_dir, star_blocks)
    validate_yaml_blocks(yaml_blocks)
    executed = run_offline_examples(kite_bin, tmp_dir)

    printf("Doc verification passed: %d markdown file(s), %d Starlark block(s), %d YAML block(s), %d example(s).\n",
        len(md_files), len(star_blocks), len(yaml_blocks), executed)
