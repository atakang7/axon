# 7. Files

[Contents](README.md) · Before: [The gate](06-gate.md) · Next: [Jobs](08-jobs.md)

**Files never travel as "the folder". They travel as an exact version, and every worker has its
own copy.** That is what git is for. You do not need to know git to use Axon.

![Files travel as exact versions](2-files.png)

## Why not one shared folder

It was our plan, and it does not hold:

| Way | Where it breaks |
|---|---|
| Network folder | The machine that holds it is off, and all work stops. Needs administrator rights. Slow with many small files |
| Folders that sync themselves | Two agents change one file, and one change is gone. A wrong delete spreads everywhere |
| Copy before and after each command (today) | We tested it: an edit made meanwhile is overwritten without a word |
| **Versions** | Both changes exist. If they touch the same lines, someone is asked |

The wish behind the shared folder stays true: **an agent never moves files.** It says
`axon start check --on pc -- make test`, and the PC tests exactly what the agent sees.

## The home of a project

Each project has one home: an ordinary git repository on one machine, normally the LAB.

- Two git settings make it refuse deletes and rewrites. So **an agent that deletes everything
  has only made a new version where everything is gone.**
- Each job has its own branch, a side line of versions. The main line moves only when work is
  accepted.
- **Every push goes to a second machine as well.** That is also only a git setting.
- If the home is off, jobs start from the second copy. If it stays off, one command makes the
  copy the new home. Both sides only add versions, so they can be joined later.

## How work comes back

1. The box changes files in `/work` as it likes.
2. A **second throwaway box** packs the changes into one parcel (`git bundle`).
3. The home checks the parcel and stores it as a new version.
4. The starter looks at it and accepts it, or not.
5. Accepting joins it with the main line, one job at a time. If two jobs changed the same
   lines, the starter gets both and decides. Then the checks run again.

**Why the second box?** A git folder can contain settings that start a program as soon as
someone looks at it. We tried it, and it worked against us. So nothing trusted ever opens a
folder an agent could write to. Only the parcel comes out, and that is plain data.

## Your own folder

Your folder stays an ordinary folder that belongs to you. Axon never changes a file in it.

- **Going in:** when you give an order, a version is made of how your folder is right now,
  unsaved work included, without touching your folder or your history. With 744 files this took
  a tenth of a second.
- **Coming out:** finished work is a branch. You take it with `axon take shop`, or `git merge`.
- If you order by phone and the PC is off, the agent starts from the last known version and
  **says which one**.

`axon` typed in your own terminal may work directly in your folder, because you are sitting
there. That is the one exception, and it still sees only this folder.

## What does not travel

- **Files the project ignores**, such as `.env` and `node_modules`. Secrets go the way of
  [keys](06-gate.md#keys). Packages are installed in the box and kept in `/cache`.
- **Big files.** Git is poor with files over about 50 MB. Git LFS, its own extension, handles
  them. If a file is left out, you are told.

## Limitations

- If a machine is destroyed in the moments before its new version was copied, that work is gone.
- Joining is about lines, not meaning. Two changes can fit as text and still break the program.
  That is why the checks run again.
- History grows. Branches of finished jobs are removed after 30 days, the main line never.
