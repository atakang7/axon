# 7. Files

[Contents](README.md) · Before: [Tools and packages](06-tools.md) · Next: [The LAB](08-lab.md)

**Files never travel as "the folder". They travel as an exact version, and every worker has its own
copy.** That is what git is for. You do not need to know git to use Axon.

![Files travel as exact versions](2-files.png)

## The home of a project

Each project has one home: an ordinary git repository on the LAB. **Only `axon` writes there.** No
box and no other machine can reach it. So an agent that deletes everything has only emptied its
own copy.

## Out and back

1. **Out:** the LAB packs one exact version and sends it into the box's volume, through Docker. That
   works the same for a box on the LAB and on the PC.
2. The box changes files in `/work` as it likes.
3. **Back:** a throwaway box without network compares `/work` with the version it started from and
   packs the difference as one new version (`git bundle`).
4. The LAB takes it only if it is not too big, starts from the right version and has the right job
   number. It goes on a side line named after the job.
5. Whoever started the job looks at it and accepts it, or not. Accepting joins it with the main
   line, one at a time. If two jobs changed the same lines, both are shown and someone decides. Then
   the checks run again.

**Why a throwaway box in step 3?** A folder can contain git settings that start a program as soon as
someone looks at it. We set such a trap, and it worked. So the box's own git settings are never
used, and nothing trusted opens the folder.

## Your own folder

Your folder stays an ordinary folder that belongs to you.

- **Going in:** with an order you give from a folder, a version is made of how it is right now,
  unsaved work included, without touching it. With 744 files that took a tenth of a second. The
  [`axon` command](14-faces.md#terminal) on that computer does it and sends it to the LAB.
- **Coming out:** `axon take shop` brings the finished work as a separate line. If you have unsaved
  changes, it does not mix them. It puts the result in a folder next to yours and says so.
- If you order by phone, the agent starts from the last version the LAB knows and **says which
  one**.

## Things that go wrong on the first day

| | |
|---|---|
| **Test settings such as `.env`** are not in git, so tests fail in the box | You give the box its own test settings once per project. Never real keys |
| **Windows ends lines differently** | Set once when a project is added, with git's own file for it |
| **A huge file** by accident | Over 50 MB is refused before it gets in, and you are told |

## Limitations

- Joining is about lines, not meaning. Two changes can fit as text and still break the program. That
  is why the checks run again.
- The newest work on a machine that is off is out of reach until it returns.
- Git is made for text. Large videos and data sets do not belong in it.
