// The Makefile is the one place that sets the flags of every go call of the gates (#1573). Without -trimpath the
// package directory is part of the go build cache key, so every worktree of the repository caches the same
// unchanged packages again (237 GB on one desktop with ~24 agent worktrees); with it a second worktree on the
// same commit reuses the first one's entries. These tests read the flags the way a recipe sees them.
import { test } from "node:test";
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { join, dirname } from "node:path";
import { fileURLToPath } from "node:url";

const repo = join(dirname(fileURLToPath(import.meta.url)), "..");

// The value of a make variable as an exported variable (GOFLAGS) or as a make variable, printed by a
// throwaway target of the test; the Makefile itself is read as it is.
function show(expr, env = {}, args = []) {
  const r = spawnSync(
    "make",
    ["-s", "--no-print-directory", `--eval=show-flags: ; @printf '%s' ${expr}`, "show-flags", ...args],
    { cwd: repo, encoding: "utf8", env: { PATH: process.env.PATH, HOME: process.env.HOME, ...env } },
  );
  assert.equal(r.status, 0, r.stderr);
  return r.stdout;
}

// Why: a worktree that builds with -trimpath shares its build cache with every other worktree on the same
// commit; one go call without it (go test, go vet, the linter, the tools) fills the cache with path-bound
// entries again. make exports GOFLAGS, so every recipe, script and tool it starts inherits the flag.
test("every go call started by make runs with -trimpath", () => {
  assert.match(show('"$$GOFLAGS"'), /(^| )-trimpath( |$)/);
});

// Why: a person who sets GOFLAGS in the shell (the desktop does, for the same reason) must still get the
// Makefile's -p=JOBS throttle and -trimpath; a variable that the Makefile only sets when the environment has
// none would drop both the moment the environment sets any flag.
test("a GOFLAGS from the environment is kept and does not remove -trimpath or the JOBS throttle", () => {
  const flags = show('"$$GOFLAGS"', { GOFLAGS: "-mod=readonly" }, ["JOBS=3"]);
  assert.match(flags, /(^| )-trimpath( |$)/);
  assert.match(flags, /(^| )-p=3( |$)/);
  assert.match(flags, /(^| )-mod=readonly( |$)/);
});

// Why: the release binaries are built with BUILDFLAGS (make build, tools/dist.sh), which keeps -trimpath of its
// own so that a release does not depend on what GOFLAGS holds in a person's shell.
test("the release build flags still carry -trimpath", () => {
  assert.match(show("'$(BUILDFLAGS)'"), /(^| )-trimpath( |$)/);
});
