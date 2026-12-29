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
                  "cat <<'E' >f\ndon't\nE\ngh pr create --base other"):
            r = run(c)
            self.assertEqual(r.returncode, 2, c)
            self.assertIn("main, not", r.stderr)

    def test_allowed(self):
        for c in ("gh pr create --head a --base main --title t", "gh pr create --title t", "gh pr create -B main", "gh pr list --base other",
                  "gh pr create --title 'use --base other'", "gh pr create --title t; tool --base other", "ls"):
            r = run(c)
            self.assertEqual((r.returncode, r.stderr), (0, ""), c)


if __name__ == "__main__":
    unittest.main()
