import { execFileSync, spawnSync } from 'node:child_process';
import { mkdtempSync, mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import assert from 'node:assert/strict';
import test from 'node:test';

const plan = fileURLToPath(new URL('plan.mjs', import.meta.url));

test('reserves existing tags and generates notes from the promoted release', t => {
  const cwd = mkdtempSync(join(tmpdir(), 'harbor-release-plan-'));
  t.after(() => rmSync(cwd, { recursive: true }));
  const git = (...args) => execFileSync('git', args, { cwd, stdio: 'pipe' });
  mkdirSync(join(cwd, 'distribution'));
  writeFileSync(join(cwd, 'latest'), 'v0.1.0-dev.31\n');
  writeFileSync(join(cwd, 'distribution/upgrade-notes.txt'), 'Reopen the popup.\n');
  git('init', '--initial-branch=main');
  git('config', 'user.name', 'Harbor release fixture');
  git('config', 'user.email', 'release@example.test');
  git('add', 'latest');
  git('commit', '-m', 'chore: set up the release channel');
  git('update-ref', 'refs/remotes/origin/release-channel', 'HEAD');
  git('rm', 'latest');
  git('add', '.');
  git('commit', '-m', 'feat: existing functionality');
  git('tag', 'v0.1.0-dev.31');
  git('commit', '--allow-empty', '-m', 'docs: edit source documentation');
  git('tag', 'v0.1.0-dev.32');

  const output = join(cwd, 'outputs');
  const notes = join(cwd, 'notes.md');
  const run = publish => spawnSync(process.execPath, [plan, notes], {
    cwd,
    encoding: 'utf8',
    env: {
      ...process.env,
      GITHUB_OUTPUT: output,
      GITHUB_SERVER_URL: 'https://github.com',
      GITHUB_REPOSITORY: 'JesseZen/agent-harbor',
      PUBLISH_RELEASE: String(publish),
    },
  });
  const docsOnly = run(true);
  assert.equal(docsOnly.status, 1);
  assert.match(docsOnly.stderr, /No releasable commits/);
  assert.equal(run(false).status, 0);
  assert.equal(readFileSync(output, 'utf8'), 'tag=v0.1.0-dev.33\n');

  git('commit', '--allow-empty', '-m', 'fix(backup): preserve restore progress');
  const release = run(true);
  assert.equal(release.status, 0, release.stderr);
  const releaseNotes = readFileSync(notes, 'utf8');
  assert.match(releaseNotes, /v0\.1\.0-dev\.31\.\.\.v0\.1\.0-dev\.33/);
  assert.match(releaseNotes, /preserve restore progress/);
  assert.match(releaseNotes, /After upgrading\n\nReopen the popup\./);
  assert.doesNotMatch(releaseNotes, /existing functionality|edit source documentation/);
  assert.equal(git('tag', '--list').toString().trim(), 'v0.1.0-dev.31\nv0.1.0-dev.32');
});
