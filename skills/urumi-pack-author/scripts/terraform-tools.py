#!/usr/bin/env python3
"""Print `tools` entries for Terraform and HashiCorp providers, with SHA-256 and size.

Usage:
  python3 terraform-tools.py --terraform 1.13.4 aws=6.27.0 random=3.7.2

It reads each release's SHA256SUMS file from releases.hashicorp.com and asks the
server for each file's size, so it needs the internet and nothing but Python 3.
Paste the first block under the profile's `tools:`, and the second into the
script that lays out the provider mirror (see references/terraform.md).

Only providers in the hashicorp namespace are on releases.hashicorp.com. For any
other provider, write its entry by hand from its GitHub release.
"""
import argparse
import struct
import sys
import urllib.error
import urllib.request

# The platforms Urumi can download tools for.
PLATFORMS = ["darwin/arm64", "darwin/amd64", "linux/amd64", "linux/arm64", "windows/amd64", "windows/arm64"]
BASE = "https://releases.hashicorp.com"


def get(url):
    with urllib.request.urlopen(url, timeout=60) as r:
        return r.read().decode()


def size(url):
    req = urllib.request.Request(url, method="HEAD")
    with urllib.request.urlopen(req, timeout=60) as r:
        return int(r.headers["Content-Length"])


def zip_names(url, total):
    """List the file names in a remote zip, reading only its end (the central directory)."""
    start = max(0, total - 65536)
    req = urllib.request.Request(url, headers={"Range": f"bytes={start}-{total - 1}"})
    with urllib.request.urlopen(req, timeout=60) as r:
        tail = r.read()
    names, i = [], tail.find(b"PK\x01\x02")
    while i != -1 and i + 46 <= len(tail):
        name_len, extra_len, comment_len = struct.unpack("<HHH", tail[i + 28:i + 34])
        names.append(tail[i + 46:i + 46 + name_len].decode())
        i = tail.find(b"PK\x01\x02", i + 46 + name_len + extra_len + comment_len)
    return names


def release_files(product, version, program=None):
    """Return {platform: {url, sha256, size, path}} for the platforms the release has.

    Without program, the program is the file in the zip whose name starts with the product's.
    """
    base = f"{BASE}/{product}/{version}"
    try:
        sums_text = get(f"{base}/{product}_{version}_SHA256SUMS")
    except urllib.error.HTTPError as e:
        sys.exit(f"{product} {version}: no SHA256SUMS at {base} ({e.code}). Check the name and version.")
    sums = {}
    for line in sums_text.splitlines():
        parts = line.split()
        if len(parts) == 2:
            sums[parts[1]] = parts[0]
    files, missing = {}, []
    for platform in PLATFORMS:
        name = f"{product}_{version}_{platform.replace('/', '_')}.zip"
        if name not in sums:
            missing.append(platform)
            continue
        url = f"{base}/{name}"
        exe = ".exe" if platform.startswith("windows/") else ""
        n = size(url)
        if program is None:
            found = [f for f in zip_names(url, n) if f.startswith(product) and not f.endswith("/")]
            if len(found) != 1:
                sys.exit(f"{name}: can't tell which file is the program ({found}). Write this entry by hand.")
            program = found[0].removesuffix(".exe")
        files[platform] = {"url": url, "sha256": sums[name], "size": n, "path": program + exe}
    if missing:
        print(f"# {product} {version} has no file for {', '.join(missing)}: "
              "people there need it installed, and pack validate warns about it unless the profile's platforms leaves it out.", file=sys.stderr)
    return files, program


def emit(name, version, files, min_version=None, version_args=None, indent="  "):
    out = [f"{indent}- name: {name}", f'{indent}  version: "{version}"']
    if min_version:
        out.append(f'{indent}  minVersion: "{min_version}"')
    if version_args:
        out.append(f"{indent}  versionArgs: [{', '.join(repr(a).replace(chr(39), chr(34)) for a in version_args)}]")
    out.append(f"{indent}  files:")
    for platform, f in files.items():
        out += [
            f"{indent}    {platform}:",
            f"{indent}      url: {f['url']}",
            f"{indent}      sha256: {f['sha256']}",
            f"{indent}      size: {f['size']}",
            f"{indent}      path: {f['path']}",
        ]
    return "\n".join(out)


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--terraform", metavar="VERSION", help="Terraform version to download, such as 1.13.4")
    ap.add_argument("--terraform-min", metavar="VERSION",
                    help="an installed Terraform at least this new is used instead (default: --terraform)")
    ap.add_argument("providers", nargs="*", metavar="NAME=VERSION", help="HashiCorp providers, such as aws=6.27.0")
    args = ap.parse_args()
    if not args.terraform and not args.providers:
        ap.error("give --terraform, providers, or both")

    blocks, mirror, all_files = [], [], []
    if args.terraform:
        files, _ = release_files("terraform", args.terraform, "terraform")
        all_files.append(files)
        blocks.append(emit("terraform", args.terraform, files, args.terraform_min, ["version"]))
    for spec in args.providers:
        name, sep, version = spec.partition("=")
        name = name.removeprefix("hashicorp/")
        if not sep or not name or not version or "/" in name:
            ap.error(f"{spec!r}: write providers as NAME=VERSION, such as aws=6.27.0")
        # The program inside a provider's zip, such as terraform-provider-aws_v6.27.0_x5, is also
        # the tool's name, so it is on PATH under that name.
        files, program = release_files(f"terraform-provider-{name}", version)
        all_files.append(files)
        blocks.append(emit(program, version, files))
        mirror.append(f"{name} {version} {program}")

    # A platform that some tool has no file for can't run the lab, so suggest leaving it out.
    runs_on = [p for p in PLATFORMS if all(p in files for files in all_files)]
    if len(runs_on) < len(PLATFORMS):
        print("# Not every tool has a file for every platform. In Urumi after 0.4.0, add this to the")
        print('# profile and set minAppVersion: "0.5.0", so other platforms are blocked before Start:')
        print(f"platforms: [{', '.join(runs_on)}]")
        print()
    print("# Paste under the profile's tools:")
    print("\n".join(blocks))
    if mirror:
        print()
        print("# Paste into the script that lays out the mirror (references/terraform.md):")
        print("providers='" + "\n".join(mirror) + "'")


if __name__ == "__main__":
    main()
