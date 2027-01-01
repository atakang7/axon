# 21 One process, many windows

## Why

Close a window and the work should go on. Open another and it should all be there.
That only holds when one program owns the agents and every window just looks.

Today the daemon owns a few of them. Terminal runs the coder inside itself, VS Code
starts its own, and Voice talks to agents behind the daemon's back. So there are
several answers to "what is running?", and permission can be walked around by
taking another road.

## The boundaries

1. **The runtime is only the loop.** It knows no plug, no daemon and no window.
2. **An agent is the runtime plus one `axon.yaml`, in its own process.** When it
   crashes, only that agent is gone.
3. **The daemon starts agents and holds state, keys and permissions.** It speaks ACP
   to them and never imports the runtime or an agent. Only daemons talk to other
   machines.
4. **A window shows and sends**, through the daemon on its own machine. It holds no
   agent, no database password and no other program's files.
5. **Plugs stay in `plug/`** and can be swapped.

`parts_test.go` guards this. Each move below tightens its table, so a closed leak
can't come back.

## What we turned down

- **The coder inside the daemon.** One crash would take every agent and the door with it.
- **Plugs inside the runtime or the daemon.** Then they can't be swapped.
- **Moving every folder first.** It touches everything and changes nothing a person
  can see.
- **Deleting the shared drive now.** The lab works on it. It goes only after its
  replacement was seen working there.

## The moves

One at a time. Axon works after each, and the old way is deleted in the same move.

- [x] **1. The daemon starts agents as processes.** The coder that runs inside the
  daemon (`coder/host/control.go`) becomes a child that speaks ACP.
- [x] **2. Terminal is a window.** It asks the daemon for a session. When no daemon
  answers, `axon` starts one.
- [x] **3. VS Code is a window.** The editor starts a small bridge to the daemon, not
  an agent.
- [x] **4. Voice, Mobile and Desktop are windows.** No calls to an agent's socket, to
  another machine or into the Hub's files.
- [x] **5. Agents leave the network to the daemon.** Their device tools ask their own
  daemon, and the daemon keeps the database password.
- [x] **6. Chrome Tools has a key.** Nobody talks to the Chrome hub without its
  token, and only a Chrome extension may be its Chrome.

## True when it's done

- Kill a window in the middle of a job: the job finishes, and another window shows it.
- Kill an agent: the daemon and every other agent go on.
- Updating the daemon never loses a running job.
- A permission question reaches every window that may answer it, and one answer ends it.
- A question nobody answers stays unanswered. The daemon never says yes for you.

## Prove it

Use real processes on a test port. Start a long job in one window, kill the window,
open another and watch the same job end. Then kill one of two agents and see the
other finish.

## Learned

- Move 1: an agent's child process must not inherit `AXON_ENV_CHILD`, the daemon's own mark.
- Move 2: a window opens the folder's one session only when it says so (an empty path); a session is resumed by its id, not its file name.
- Move 3: the trace's place came over the agent's stderr, which a bridge does not carry; it is part of the state now.
- Move 4: an agent that has done nothing yet was in no list, so a window could not find it; the daemon now lists every open door.
- Move 5: the daemon is a plain reverse proxy for its agents and signs each call with the agent's name, so the other machine's rules did not have to change. An agent still reads the shared settings file, where a database password may stand; it just no longer uses it.
- Jobs: a prompt the daemon took is in its state file before it says yes. A daemon that was killed goes on with the one under way, telling the agent to look at what is done already, then with the ones that waited. After three tries it gives up and says so.
- Move 6: whoever needs Chrome first still starts the hub, as before; the key was what was missing. To use a Chrome on another machine, give both the same `AXON_CHROME_HUB_KEY`.
