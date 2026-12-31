# Share from Windows

`install.sh` is for macOS and Linux. On Windows 10 or 11, install `ct-agent` from PowerShell. These steps download the agent for this PC and `SHA256SUMS` into `~\.communitytokens\bin`, refuse a download whose checksum does not match, then enroll and serve.

Set `$server` in the first line to the address of the gateway whose page gave you the code, such as `https://frankfurt.communitytokens.org`. A code works only on the gateway that made it. Replace `CODE` with the code from that page, under "Share your computer".

When a `ct-agent` is open on this PC, stop it first with `~\.communitytokens\bin\ct-agent.exe stop`. Windows keeps a program's file in place while it runs, and an open agent goes on serving the gateway it started with.

The steps download from the gateway in `$server`, so they trust that gateway. To trust a [GitHub release](https://github.com/economyofwisdom/communitytokens.org/releases) instead, write the release's download address in place of `$server/dl` in both `Invoke-WebRequest` lines: `https://github.com/economyofwisdom/communitytokens.org/releases/download/vX.Y.Z` with the release's tag. The agent and `SHA256SUMS` then both come from the release, and `$server` stays the gateway you enroll on ([ADR 0046](adr/0046-install-sh-carries-the-checksums-of-the-release-it-names.md)). With [gh](https://cli.github.com) 2.49.0 or later, `gh attestation verify "$dir\$file.download" -R economyofwisdom/communitytokens.org` before the `Move-Item` line also checks that the release workflow of this repository built it.

```powershell
$server = 'https://communitytokens.org'
$ProgressPreference = 'SilentlyContinue'
$arch = if ($env:PROCESSOR_ARCHITECTURE -eq 'ARM64') { 'arm64' } else { 'amd64' }
$file = "ct-agent-windows-$arch.exe"
$dir = Join-Path $HOME '.communitytokens\bin'
New-Item -ItemType Directory -Force -Path $dir | Out-Null
Invoke-WebRequest "$server/dl/SHA256SUMS" -OutFile "$dir\SHA256SUMS"
Invoke-WebRequest "$server/dl/$file" -OutFile "$dir\$file.download"
$want = (Get-Content "$dir\SHA256SUMS" | Where-Object { $_ -match "^([0-9a-f]{64})  $([regex]::Escape($file))$" } | ForEach-Object { $Matches[1] })
$got = (Get-FileHash "$dir\$file.download" -Algorithm SHA256).Hash.ToLower()
if (-not $want -or $got -ne $want) { Remove-Item "$dir\$file.download"; throw "$file does not match SHA256SUMS; nothing was installed" }
Move-Item -Force "$dir\$file.download" "$dir\ct-agent.exe"
& "$dir\ct-agent.exe" enroll CODE --server $server
& "$dir\ct-agent.exe" run
```

To serve again later, run `~\.communitytokens\bin\ct-agent.exe run`. Ctrl-C stops it at once, and Ctrl-Break lets the calls in flight finish first. An app that supervises `ct-agent` on Windows passes inherited handle values to `--token-fd` and `--engine-key-fd`, and drains it with Ctrl-Break; [docs/architecture/3-components-agent.md](architecture/3-components-agent.md#on-windows) has the details.

To share only at some hours, run `~\.communitytokens\bin\ct-agent.exe configure --online "Mo-Fr 18:00-08:00; Sa,Su 00:00-24:00"`. Outside them the box stays connected and takes no calls. An open agent follows the new hours within 30 seconds (restart one that started before version 0.1.39), and `--online 24/7` clears them. The hours run on this PC's clock. After a change of its time zone, stop the agent and run it again.

To take a break at any time, run `~\.communitytokens\bin\ct-agent.exe pause`. The box stays connected, shows as paused and takes no new calls, and the calls in flight finish. `ct-agent.exe resume` ends the pause.

To take the box off the network for good, run `~\.communitytokens\bin\ct-agent.exe leave`: it says what stays public, then asks for the owner key and the box's name ([ADR 0069](adr/0069-a-producer-takes-their-own-box-off-the-network.md)). Windows keeps a program's file while it runs, so `leave` and `uninstall` may leave the `~\.communitytokens` folder behind. Delete it in Explorer once the command has ended.
