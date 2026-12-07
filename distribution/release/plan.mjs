import { execFileSync } from 'node:child_process';
import { appendFileSync, readFileSync, writeFileSync } from 'node:fs';
import { analyzeCommits } from '@semantic-release/commit-analyzer';
import { generateNotes } from '@semantic-release/release-notes-generator';

const developmentTag = /^v0\.1\.0-dev\.(\d+)$/;
const git = (...args) => execFileSync('git', args, { encoding: 'utf8' }).trim();
const previousTag = git('show', 'refs/remotes/origin/release-channel:latest');
if (!developmentTag.test(previousTag)) {
  throw new Error(`Unexpected default release tag: ${previousTag}`);
}
const previousHead = git('rev-parse', `${previousTag}^{commit}`);
const head = git('rev-parse', 'HEAD');
git('merge-base', '--is-ancestor', previousHead, head);

const existingNumbers = git('tag', '--list', 'v0.1.0-dev.*')
  .split('\n')
  .map(tag => developmentTag.exec(tag)?.[1])
  .filter(number => number !== undefined)
  .map(Number);
const tag = `v0.1.0-dev.${Math.max(...existingNumbers) + 1}`;
const history = git('log', '-z', '--format=%H%x00%B', `${previousHead}..${head}`);
const commits = [];
if (history) {
  const fields = history.slice(0, -1).split('\0');
  for (let i = 0; i < fields.length; i += 2) {
    commits.push({ hash: fields[i], message: fields[i + 1] });
  }
}

const logger = console;
const releaseType = await analyzeCommits({}, { commits, logger });
if (process.env.PUBLISH_RELEASE === 'true' && !releaseType) {
  throw new Error(`No releasable commits since ${previousTag}.`);
}
const repositoryUrl = `${process.env.GITHUB_SERVER_URL}/${process.env.GITHUB_REPOSITORY}.git`;
const notes = await generateNotes({}, {
  commits,
  logger,
  cwd: process.cwd(),
  options: { repositoryUrl },
  lastRelease: { gitHead: previousHead, gitTag: previousTag, version: previousTag.slice(1) },
  nextRelease: { gitHead: head, gitTag: tag, version: tag.slice(1) },
});
const upgradeNotes = readFileSync('distribution/upgrade-notes.txt', 'utf8').trim();
writeFileSync(process.argv[2], notes + (upgradeNotes ? `\n## After upgrading\n\n${upgradeNotes}\n` : ''));
appendFileSync(process.env.GITHUB_OUTPUT, `tag=${tag}\n`);
console.log(`Planned ${tag} at ${head} (since ${previousTag}).`);
