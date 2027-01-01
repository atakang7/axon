# 12 Test: the sandbox and the shared drive

## Why

The next piece puts every tool in a sandbox, and one thing in it may simply not
work. Agents on different machines share files over a network drive. On Windows,
Axon opens that drive by its network address and not as a normal folder. A sandbox
that is kept away from your own network may not reach it, and the documents of the
sandbox we picked don't say.

It's cheaper to know now than to find out with half of it built. So this piece
gives an answer and not a feature.

The sandbox is the system's own, because that is what Claude Code and Codex use on
people's own computers. Microsoft's open [MXC](https://github.com/microsoft/mxc)
puts Windows, Linux and Mac behind one interface.

## What we turned down

- **Docker.** On Windows and Mac it needs a hidden Linux machine, and a Windows app
  can't really be tested inside it.
- **Assuming it works.** Everything we know so far says it doesn't.

## True when it's done

This file has a short answer at the end: what was tried, on which system version,
and what happened. It says which of these two roads piece 13 takes:

- **It works:** a command in the sandbox can change a file in the project's folder
  on the drive. It can't open the folder next to it, reach your other devices or
  find the drive's password.
- **It doesn't:** the agent works on a copy on the local disk, and the daemon moves
  files to and from the drive. The sandbox then never needs the drive at all.

## Prove it

Run it for real, on Windows, against a real network drive. Try each thing that must
be refused, and see it refused. A setting that should block something is not proof
that it does.

Note also how long a command takes to start in the sandbox. An agent runs hundreds
of them.

## Leave alone

Axon's code. The experiment is thrown away, and the answer is kept.

## Answer

**Road 2: It doesn't — the agent works on a local disk copy, and the daemon syncs with the shared drive.**

Tested on Windows 11 Pro 26H2 (Build 26300.10251) using a Windows AppContainer (`CreateAppContainerProfile` + `PROC_THREAD_ATTRIBUTE_SECURITY_CAPABILITIES` with no `privateNetworkClientServer` capability and a DACL grant on one temp folder only):

- Write inside the granted local folder: succeeded (`code=0`).
- Read a sibling folder: refused (`Access is denied.`).
- Read the user's home folder: refused (`Access is denied.`).
- Access a UNC/SMB path (`\\127.0.0.1\C$`): refused (`Network access is denied.`).
- Connect to a local TCP listener (`127.0.0.1`): refused (`curl` exit 28).
- Average command startup (`cmd.exe /c echo ok`, 10 runs): **~61 ms**.

Because withholding private-network capability is what keeps the sandbox off the LAN/Tailnet and local daemon, and that same wall blocks UNC/SMB shares, Piece 13 will give each agent a local copy of its project and let the daemon handle syncing with the shared drive outside the sandbox.
