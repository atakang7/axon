# 6. Tools and packages

[Contents](README.md) · Before: [The gate](05-gate.md) · Next: [Files](07-files.md)

**Boxes have no internet, so their tools are put in before. The result is a normal Docker image,
and every box starts from a fresh copy of it.**

## Three steps, and code never runs with internet

| | Step | Internet | Runs strangers' code | Sees your code |
|---|---|---|---|---|
| 1 | **Download** what the list says, such as `package.json` | Package sites only | **No** | No, only the list |
| 2 | **Install**, which may run code from the packages | **No** | Yes | No |
| 3 | **Save** as an image (`docker commit`) | | | |

Installing packages is the most common way to catch something bad. Here the step that runs
strangers' code has no way out, and the step with a way out runs nothing.

Step 1 goes through Squid, a proxy with a short list of package sites. It refuses everything else
and every address inside the house.

## Why an image

- **Fast.** Made once per list. Docker shares the unchanged parts, so ten boxes do not need ten
  copies on disk.
- **A box cannot poison the next one.** In our test job 1 changed a package. Job 2 got the clean
  one. An earlier version had a shared package folder, and the reviewers were right that one bad
  job could infect all later ones.
- **Its name is made from the list.** A changed list is another image. So a list written by a
  tricked agent only affects jobs that use this very list.

## When the agent needs a new package

It changes the list, runs `axon tools`, and goes on in a new box with the same work. For projects
you marked as careful, you see the new names first.

## Which base

You choose it once per project, from a short list: the Axon image with common languages, or any
image you name. **A project cannot choose by itself.** Files such as a Dockerfile or
`.devcontainer` in a project are ignored, because building them runs code with internet. We tried
it: a two-line Dockerfile carried out a secret, and even with the network switched off another
line still could.

Special programs are added by a small setup script that you approve. It goes through the same
three steps.

## A database beside the box

From a short list that we ship: PostgreSQL, MySQL, Redis. Each runs without any rights, and shares
the box's `localhost`. PostgreSQL was tried this way and works. A database can run commands, so it
is treated like the box: no internet, no keys.

## Limitations

- **Packages that download more while installing** do not work. They need a setup script.
- Python packages without a ready-made file run code when downloaded, so they are refused in
  step 1.
- The name of a package is also text that goes out. Someone would need a fake package on a known
  site to read a few letters at a time. We accept that.
- The first job with a new list waits for the installation, often a minute or more.
