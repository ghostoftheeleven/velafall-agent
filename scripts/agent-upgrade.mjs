// Disposable Windows runner only. Replace SSH transport with local stdin.
import { spawnSync } from 'node:child_process';
import { readFileSync, existsSync } from 'node:fs';
import { join } from 'node:path';
import { createHash } from 'node:crypto';

function windowsCommand(exec, script, timeoutMs) {
  // One non-interactive statement on stdin works with cmd and PowerShell SSH shells.
  return exec('powershell.exe -NoProfile -NonInteractive -Command -', {
    input: "try { $ErrorActionPreference='Stop'; " + script + " } catch { exit 1 }; exit 0\r\n",
    timeoutMs, maxOutputBytes: 65536,
  });
}

function inspectWindows(origin) {
  return [
    "$dir=Join-Path $env:ProgramW6432 'Velafall Agent'",
    "$registration=Join-Path $dir 'agent.json'",
    "if (((Get-Item -LiteralPath $dir).Attributes -band [IO.FileAttributes]::ReparsePoint) -or ((Get-Item -LiteralPath $registration).Attributes -band [IO.FileAttributes]::ReparsePoint)) { exit 1 }",
    "$state=[IO.File]::ReadAllText($registration) | ConvertFrom-Json",
    `if ($state.panel -cne '${origin}') { exit 42 }`,
    "$digest=[Security.Cryptography.SHA256]::Create().ComputeHash([Text.Encoding]::UTF8.GetBytes($state.secret))",
    "[Console]::WriteLine(('{0} {1}' -f $state.id,[BitConverter]::ToString($digest).Replace('-','').ToLowerInvariant()))",
  ].join('; ');
}

function windowsInstaller(origin, script, amd64, arm64, plugins, updates) {
  return [
    "& { $ErrorActionPreference='Stop'",
    "$client=New-Object Net.WebClient",
    `try { $bytes=$client.DownloadData('${origin}/api/agent/install.ps1') } finally { $client.Dispose() }`,
    "$hash=[BitConverter]::ToString([Security.Cryptography.SHA256]::Create().ComputeHash($bytes)).Replace('-','')",
    `if ($hash -ne '${script}') { throw 'SHA-256 mismatch' }`,
    `& ([scriptblock]::Create([Text.Encoding]::UTF8.GetString($bytes).TrimStart([char]0xfeff))) -Panel '${origin}' -Amd64 '${amd64}' -Arm64 '${arm64}'${plugins ? ' -Plugins' : updates ? ' -Updates' : ''} }`,
  ].join('; ');
}

if (process.env.GITHUB_ACTIONS !== 'true' || process.env.TEST_RUNNER_TYPE !== 'github-hosted') throw Error('CI only');
const [origin, binary] = process.argv.slice(2);
if (!/^https:\/\/localhost:\d+$/.test(origin)) throw Error('Expected local fixture');
const dir = join(process.env.ProgramW6432, 'Velafall Agent');
const digest = value => createHash('sha256').update(value).digest('hex');
const registration = () => readFileSync(join(dir, 'agent.json'));
const before = digest(registration());
const run = async (command, { input, timeoutMs }) => {
  const [file, ...args] = command.split(' ');
  const result = spawnSync(file, args, { input, encoding: 'utf8', timeout: timeoutMs });
  if (result.status !== 0) throw Error('PowerShell failed with status ' + result.status);
  return { code: 0, stdout: result.stdout, stderr: '' };
};
const check = await windowsCommand(run, inspectWindows(origin), 20000);
if (check.stdout.trim() !== '42 ' + digest(JSON.parse(registration()).secret)) throw Error('Registration check failed');
const hash = digest(readFileSync(binary));
const installer = windowsInstaller(origin, digest(readFileSync('install.ps1')), hash, hash, false, true);
await windowsCommand(run, installer, 90000);
if (before !== digest(registration()) || !existsSync(join(dir, 'update.request')) || existsSync(join(dir, 'plugins.enabled'))) {
  throw Error('Expected unchanged registration and monitoring permissions with updates enabled');
}
