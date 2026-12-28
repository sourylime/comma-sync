#!/usr/bin/env python3
"""Checks that nothing personal is about to be published. Prints what it finds; exit 1 if anything.

  tools/privacy_check.py tree              every tracked file as it is now
  tools/privacy_check.py history           every version of every file, commit and tag, on every branch
  tools/privacy_check.py files PATH...     built apps or installers (unpack them first), before a release
  tools/privacy_check.py staged            what is about to be committed (used by the pre-commit hook)
  tools/privacy_check.py message FILE      a commit message (used by the commit-msg hook)
  tools/privacy_check.py push REMOTE       what is about to be pushed (used by the pre-push hook)

This file is published, so it holds only general patterns. The owner's own details (names,
computer names, device ids) are listed one regular expression per line in plan/private-terms.txt,
which is never committed. Without that file the check still runs, but a push is refused.
Add --generic to run without it on purpose (CI does).

Everything found is listed, however long that gets, with a count of each kind at the end.

It can't read pictures: look at every new screenshot yourself before committing it.
"""
import collections
import gzip
import os
import re
import subprocess
import sys
import zlib

ZERO = "0" * 40
LOCAL_ONLY = re.compile(r"^refs/heads/(archive/|beta-|.*wip)", re.I)
PRIVATE_PATHS = re.compile(
    r"(^|/)(plan|claude-history|linux-machine|\.claude|\.ssh)/|(^|/)(START-HERE|CLAUDE)[^/]*\.md$"
    r"|(^|/)(id_(rsa|ed25519|ecdsa)[^/]*|known_hosts|authorized_keys|\.netrc|\.env|\.?nas-credentials|keychain-pass)$"
    r"|\.(jsonl|gpx|hevc|mp4|ts|pem|p12|keychain(-db)?|mobileprovision)$", re.I)
PATTERNS = {
    "home folder": rb"(?:/Users/|/home/|[A-Z]:\\{1,2}Users\\{1,2})(?!runner|user\b|you\b|someone\b|name\b|\.|<|\$)[A-Za-z0-9_][A-Za-z0-9._-]*",
    "comma device id": rb"\bcomma-[0-9a-f]{8}\b",
    "drive id": rb"\b[0-9a-f]{8}--[0-9a-f]{10}\b",
    "private key": rb"-----BEGIN [A-Z ]*PRIVATE KEY-----\s+[A-Za-z0-9+/=]{16}",
    "access token": rb"\b(?:gh[pousr]_[A-Za-z0-9]{30,}|github_pat_\w{30,}|sk-ant-[\w-]{20,}|AKIA[0-9A-Z]{16}|tskey-[\w-]{10,})",
}
TEXT_ONLY = {
    "email address": rb"\b[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}\b",
    "SSH public key": rb"\bssh-(?:ed25519|rsa) AAAA[A-Za-z0-9+/]{40,}",
    "Tailscale name": rb"\b[a-z0-9-]+\.ts\.net\b",
    "network address": rb"\b(?:192\.168\.\d{1,3}\.\d{1,3}|100\.(?:6[4-9]|[7-9]\d|1[01]\d|12[0-7])\.\d{1,3}\.\d{1,3})\b",
    "hardware address": rb"\b(?:[0-9a-fA-F]{2}:){5}[0-9a-fA-F]{2}\b",
    "map position": rb"-?\b\d{1,2}\.\d{5,}\s*,\s*-?\d{1,3}\.\d{5,}",
}
# Made up, or public on purpose.
ALLOWED = re.compile(
    rb"^(?:0000(?:beef|007b)--(?:cafe|feedbeef)\w+|comma-(?:1a2b3c4d|a3f9c1d7)|192\.168\.[01]\.\d+"
    rb"|(?:\d+\+)?sourylime@users\.noreply\.github\.com|noreply@(?:anthropic|github)\.com|git@github\.com"
    rb"|[\w.@-]*@(?:openssh\.com|libssh\.org|lysator\.liu\.se)|[\w.-]+@example\.(?:com|org))$")
OK_EMAIL = re.compile(r"^((\d+\+)?[\w-]+@users\.noreply\.github\.com|noreply@github\.com)$")


def git(*args, data=None):
    r = subprocess.run(["git", *args], input=data, capture_output=True)
    if r.returncode:
        sys.exit("privacy check: git %s failed: %s" % (args[0], r.stderr.decode(errors="replace").strip()))
    return r.stdout


def private_terms():
    common = os.path.abspath(git("rev-parse", "--git-common-dir").decode().strip())
    path = os.path.join(os.path.dirname(common), "plan", "private-terms.txt")
    try:
        with open(path, "rb") as f:
            lines = [l.strip() for l in f if l.strip() and not l.startswith(b"#")]
    except OSError:
        return None
    return re.compile(b"|".join(b"(?:%s)" % l for l in lines), re.I) if lines else None


class Check:
    def __init__(self, terms):
        self.terms = terms
        self.found = {}  # (where, what, value), in the order found
        self.seen = 0
        self.pictures = set()

    def add(self, where, what, value=""):
        self.found.setdefault((where, what, " ".join(value.split())))

    def path(self, p, where=None):
        if PRIVATE_PATHS.search(p):
            self.add(where or p, "private file")
        if self.terms and self.terms.search(p.encode()):
            self.add(where or p, "private detail in the file name")

    def data(self, where, d):
        self.seen += 1
        if d[:2] == b"\x1f\x8b":  # what is packed inside is published too
            try:
                self.data(where + " (unpacked)", gzip.decompress(d))
                self.seen -= 1
            except (OSError, EOFError, zlib.error):
                pass
        binary = b"\0" in d[:8000]
        rules = dict(PATTERNS) if binary else {**PATTERNS, **TEXT_ONLY}
        views = [d]
        if d[:2] == b"MZ" or b"\0C\0:\0\\" in d:  # Windows programs store text as UTF-16
            views.append(d.replace(b"\0", b""))
        for v in views:
            for what, rx in rules.items():
                for m in re.finditer(rx, v):
                    if not ALLOWED.match(m.group(0)):
                        self.add(where, what, m.group(0).decode("latin1"))
            if self.terms:
                for m in self.terms.finditer(v):
                    self.add(where, "private detail", m.group(0).decode("latin1"))
        if d[:3] == b"\xff\xd8\xff" or d[:8] == b"\x89PNG\r\n\x1a\n" or d[:4] == b"GIF8":
            self.pictures.add(where)
            for i in (m.start() for m in re.finditer(rb"Exif\0\0|eXIf", d)):  # at most 64 KB each
                if re.search(rb"\x88\x25\x00\x04|\x25\x88\x04\x00", d[i:i + 65536]):
                    self.add(where, "GPS position in the picture")
            for m in re.finditer(rb"(?:tEXt|iTXt)(Author|Artist|Copyright|Source|Comment)\0([^\0]{2,})", d):
                self.add(where, "picture metadata", m.group(0)[4:].decode("latin1"))

    def objects(self, listing):
        """listing: 'sha path' lines, as rev-list --objects prints them."""
        names = {}
        for line in listing.splitlines():
            sha, _, p = line.partition(" ")
            names.setdefault(sha, p)
        if not names:
            return
        out = git("cat-file", "--batch", data=("\n".join(names) + "\n").encode())
        i = 0
        while i < len(out):
            j = out.index(b"\n", i)
            head = out[i:j].decode().split()
            if len(head) != 3:
                sys.exit("privacy check: can't read %s" % " ".join(head))
            sha, kind, size = head[0], head[1], int(head[2])
            d = out[j + 1:j + 1 + size]
            i = j + 2 + size
            if kind == "blob":
                where = "%s (%s)" % (names[sha] or "?", sha[:8])
                self.path(names[sha], where)
                self.data(where, d)
            elif kind in ("commit", "tag"):
                self.data("%s %s" % (kind, sha[:8]), d)
                for who in re.findall(rb"^(?:author|committer|tagger) .*?<([^>]*)>", d.split(b"\n\n")[0], re.M):
                    if not OK_EMAIL.match(who.decode(errors="replace")):
                        self.add("%s %s" % (kind, sha[:8]), "real email on the commit", who.decode(errors="replace"))

    def names(self, *revs):
        """Every file name in these commits: rev-list names identical files only once."""
        for p in set(git("log", "-m", "--root", "--name-only", "-z", "--format=", *revs).decode(errors="replace").split("\0")):
            if p.strip():
                self.path(p.strip())

    def finish(self, label):
        for where, what, value in self.found:
            print("  %s: %s%s" % (where, what, "  ->  " + value if value else ""), file=sys.stderr)
        if len(self.found) > 1:
            kinds = collections.Counter(what for _, what, _ in self.found).most_common()
            print("  in all: " + ", ".join("%d x %s" % (n, what) for what, n in kinds), file=sys.stderr)
        note = "" if self.terms else " (general patterns only: plan/private-terms.txt not used)"
        if self.found:
            print("privacy check: %d problem(s) in %s%s" % (len(self.found), label, note), file=sys.stderr)
            return 1
        print("privacy check: %s: %d item(s) checked, nothing personal found%s" % (label, self.seen, note), file=sys.stderr)
        return 0


def push(c, remote):
    bad = 0
    for line in sys.stdin.read().splitlines():
        lref, lsha, rref, rsha = (line.split() + [""] * 4)[:4]
        if not lsha or lsha == ZERO:
            continue  # deleting something on the remote sends no content
        if LOCAL_ONLY.search(rref):
            print("privacy check: %s is a local-only branch. Merge what you want released into main." % rref, file=sys.stderr)
            bad = 1
            continue
        # Skip only what this remote is known to have, so nothing new goes unread.
        new = [lsha, "--not", "--remotes=" + remote]
        c.objects(git("rev-list", "--objects", *new).decode(errors="replace"))
        c.names(*new)
        if git("cat-file", "-t", lsha).strip() == b"tag":
            c.objects(lsha)
        c.data("name " + rref, rref.encode())
    if c.pictures:
        print("privacy check: new pictures are being published. Look at each one yourself:", file=sys.stderr)
        for p in sorted(c.pictures):
            print("  " + p, file=sys.stderr)
    r = c.finish("what is being pushed") | bad
    if r:
        print("Nothing was pushed.", file=sys.stderr)
    return r


def main():
    args = [a for a in sys.argv[1:] if a != "--generic"]
    generic = len(args) != len(sys.argv) - 1
    if not args or args[0] not in ("tree", "history", "files", "staged", "message", "push"):
        print(__doc__)
        return 2
    mode, rest = args[0], args[1:]
    terms = None if generic else private_terms()
    c = Check(terms)
    if terms is None and not generic:
        print("privacy check: plan/private-terms.txt is missing or empty, so your own details can't be checked.", file=sys.stderr)
        if mode == "push":
            print("Nothing was pushed. Restore that file first (see START-HERE.md).", file=sys.stderr)
            return 1
    if mode == "tree":
        c.objects("\n".join(l.split()[2] + " " + l.split("\t", 1)[1] for l in
                            git("-c", "core.quotepath=off", "ls-tree", "-r", "--full-tree", "HEAD").decode().splitlines()))
        return c.finish("the current files")
    if mode == "history":
        c.objects(git("rev-list", "--objects", "--all").decode(errors="replace"))
        c.names("--all")
        for ref in git("for-each-ref", "--format=%(refname)").decode().split():
            c.data("name " + ref, ref.encode())
        return c.finish("the whole history")
    if mode == "staged":
        for who in ("GIT_AUTHOR_IDENT", "GIT_COMMITTER_IDENT"):
            m = re.search(r"<([^>]*)>", git("var", who).decode())
            if m and not OK_EMAIL.match(m.group(1)):
                c.add("this commit", "would carry a real email", m.group(1))
        for p in git("diff", "--cached", "--name-only", "-z", "--diff-filter=ACMRT").decode().split("\0"):
            if p:
                c.path(p)
                c.data(p, git("show", ":" + p))
        if c.pictures:
            print("privacy check: look at these pictures yourself: " + ", ".join(sorted(c.pictures)), file=sys.stderr)
        return c.finish("this commit")
    if mode == "message":
        with open(rest[0], "rb") as f:
            c.data("commit message", b"\n".join(l for l in f.read().split(b"\n") if not l.startswith(b"#")))
        return c.finish("the commit message")
    if mode == "files":
        for top in rest:
            found = [top] if os.path.isfile(top) else [os.path.join(r, f) for r, _, fs in os.walk(top) for f in fs]
            if not found:
                sys.exit("privacy check: nothing at " + top)
            for p in found:
                if not os.path.islink(p):
                    with open(p, "rb") as f:
                        c.data(p, f.read())
        return c.finish("those files")
    return push(c, rest[0] if rest else "origin")


sys.exit(main())
