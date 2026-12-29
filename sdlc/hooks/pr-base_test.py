"""Runs sdlc/hooks/pr-base as Claude Code does. Part of make check."""
import json
import pathlib
import subprocess
import unittest

HOOK = pathlib.Path(__file__).with_name("pr-base")


def run(command):
    return subprocess.run([HOOK], input=json.dumps({"tool_name": "Bash", "tool_input": {"command": command}}), text=True,
                          capture_output=True, check=False)


class PRBase(unittest.TestCase):
    def test_blocked(self):
        for c in ("gh pr create --head a --base sdlc/0001-x/spec-r2 --title t", "gh pr create --base=other", "gh pr create -B other",
                  "git push && gh pr create \\\n  --title 'a; b' \\\n  --base other", "gh pr edit 13 --base other", "x=$(gh pr create --base other)",
                  "cat <<'E' >f\ndon't\nE\ngh pr create --base other",
                  "gh pr create --title t --body \"$(cat <<'EOF'\nfix \"a (b) c\" here; don't\nEOF\n)\" --base other", "gh pr new --base other", "gh --repo=o/r pr create --base other", "gh pr -Ro/r create --base other",
                  "gh pr create --body \"$(echo \"a # b\")\" --base other", "gh pr create --body \"Text\n## Notes\" --base other",
                  "gh pr -R o/r create --base other", "/usr/bin/gh pr create --base other", "gh pr create -fB other",
                  "gh pr create --title x 2>&1 --base other", "# here's the PR\ngh pr create --base other\n# that's all",
                  "gh -R o/r pr create --base other", "gh api -X PATCH repos/o/r/pulls/13 -f base=other"):
            r = run(c)
            self.assertEqual(r.returncode, 2, c)
            self.assertIn("main, not", r.stderr)

    def test_allowed(self):
        for c in ("gh pr create --head a --base main --title t", "gh pr create --title t", "gh pr create -B main", "gh pr list --base other",
                  "gh pr create --title 'use --base other'", "gh pr create --title t; tool --base other", "ls", "gh pr list --label new --base release", "gh pr create --base main>log", "gh pr create --base=main >/dev/null 2>&1", "cat <<\\EOF >doc\ngh pr create --base other\nEOF",
                  "cat <<'END-X' >doc\ngh pr create --base other\nEND-X", "# it's ready\ngh pr create --base main\ngit log --base x",
                  "cat <<'E' >f\ndon't\nE\ngh pr create --base \"main\"",
                  "cat >doc <<EOF\nuse gh pr create --base other\nEOF\nls", "cat <<EOF\nEOF\ngh pr create --base main",
                  "gh api -X PATCH repos/o/r/pulls/13 -F body=@f", "gh api -X PATCH repos/o/r/pulls/13 -f base=main"):
            r = run(c)
            self.assertEqual((r.returncode, r.stderr), (0, ""), c)


if __name__ == "__main__":
    unittest.main()
