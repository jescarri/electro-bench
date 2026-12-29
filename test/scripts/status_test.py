#!/usr/bin/env python3
"""sdlc/bin/status in a temporary repository with a bare origin: which copy of a branch it reads (R33)."""
import os
import pathlib
import subprocess
import tempfile
import unittest

STATUS = pathlib.Path(__file__).resolve().parents[2] / "sdlc/bin/status"
BRANCH = "sdlc/0001-thing/intent"
ENV = {
    **{k: v for k, v in os.environ.items() if not k.startswith("GIT_")},
    "GIT_CONFIG_GLOBAL": "/dev/null", "GIT_CONFIG_NOSYSTEM": "1",
    "GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@example.com",
    "GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@example.com",
}


class Status(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.repo = pathlib.Path(tmp.name) / "repo"
        self.run_in(tmp.name, "git", "init", "-q", "--bare", "-b", "main", "origin.git")
        self.run_in(tmp.name, "git", "init", "-q", "-b", "main", "repo")
        self.git("remote", "add", "origin", "../origin.git")
        self.commit("sdlc/config.yml", "default_branch: main\nmr_cli: gh\ngate_intent: someone\n")
        self.git("push", "-q", "origin", "main")
        self.git("switch", "-q", "-c", BRANCH)
        self.commit("notes.md", "start\n")

    def run_in(self, folder, *args):
        r = subprocess.run(args, cwd=folder, env=ENV, capture_output=True, text=True)
        self.assertEqual(r.returncode, 0, f"{args}: {r.stdout}{r.stderr}")
        return r.stdout

    def git(self, *args):
        return self.run_in(self.repo, "git", *args)

    def commit(self, name, text):
        path = self.repo / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(text)
        self.git("add", "-A")
        self.git("commit", "-q", "-m", name)

    def intent(self):
        self.commit("sdlc/work/0001-thing/intent.md", "# Intent\n")

    def push(self):
        self.git("push", "-q", "origin", BRANCH)

    def next(self):
        self.git("switch", "-q", "main")
        return self.run_in(self.repo, str(STATUS), "--next").strip()

    MERGE = f"0001-thing: merge MR {BRANCH} (gate: someone)"
    MISSING = "0001-thing: /sdlc-intent (intent.md missing)"

    def test_local_behind_reads_github(self):
        self.intent()
        self.push()
        self.git("reset", "-q", "--hard", "HEAD~1")
        self.assertEqual(self.next(), self.MERGE)

    def test_local_ahead_reads_local(self):
        self.push()
        self.intent()
        self.assertEqual(self.next(), self.MERGE)

    def test_diverged_reads_github(self):
        self.push()
        self.git("reset", "-q", "--hard", "HEAD~1")
        self.intent()  # only in the local copy, which lacks GitHub's commit
        self.assertEqual(self.next(), self.MISSING)

    def test_only_local(self):
        self.intent()
        self.assertEqual(self.next(), self.MERGE)

    def test_only_on_github(self):
        self.intent()
        self.push()
        self.git("switch", "-q", "main")
        self.git("branch", "-q", "-D", BRANCH)
        self.assertEqual(self.next(), self.MERGE)

    def test_a_build_branch_that_is_behind_is_still_in_progress(self):
        self.git("switch", "-q", "main")
        for name in ("intent.md", "spec.md", "plan.md"):
            self.commit(f"sdlc/work/0001-thing/{name}", "# x\n")
        self.commit("sdlc/work/0001-thing/tickets/01-a.md", "Status: todo\nBlocked by: None\n")
        self.git("push", "-q", "origin", "main")
        self.git("switch", "-q", "-c", "sdlc/0001-thing/build-01")
        self.commit("code.txt", "x\n")
        self.git("push", "-q", "origin", "sdlc/0001-thing/build-01")
        self.git("reset", "-q", "--hard", "HEAD~1")
        self.assertEqual(self.next(), "0001-thing: finish/merge build MR(s): build-01")


if __name__ == "__main__":
    unittest.main()
