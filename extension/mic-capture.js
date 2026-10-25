"use strict";
// Host-side microphone capture. VS Code webviews are denied getUserMedia, so
// on Windows the extension host records itself: a PowerShell child drives the
// winmm waveIn API (no installs needed) and streams raw 16 kHz mono PCM16 LE
// on stdout, the format the speech gateway expects.

const RATE = 16000;

const WAVE_IN = `
using System; using System.IO; using System.Runtime.InteropServices; using System.Threading;
public static class CortexMic {
  [StructLayout(LayoutKind.Sequential)] struct Fmt { public ushort tag, ch; public uint rate, bps; public ushort align, bits, cb; }
  [StructLayout(LayoutKind.Sequential)] struct Hdr { public IntPtr data; public uint len, rec; public IntPtr user; public uint flags, loops; public IntPtr next, res; }
  [DllImport("winmm.dll")] static extern int waveInOpen(out IntPtr h, int dev, ref Fmt f, IntPtr cb, IntPtr inst, int flags);
  [DllImport("winmm.dll")] static extern int waveInPrepareHeader(IntPtr h, IntPtr hdr, int size);
  [DllImport("winmm.dll")] static extern int waveInAddBuffer(IntPtr h, IntPtr hdr, int size);
  [DllImport("winmm.dll")] static extern int waveInStart(IntPtr h);
  public static int Run(int rate) {
    var f = new Fmt { tag = 1, ch = 1, rate = (uint)rate, bps = (uint)rate * 2, align = 2, bits = 16 };
    IntPtr h; int rc = waveInOpen(out h, -1, ref f, IntPtr.Zero, IntPtr.Zero, 0);
    if (rc != 0) { Console.Error.WriteLine("waveInOpen failed: " + rc); return 2; }
    int size = Marshal.SizeOf(typeof(Hdr)), bytes = rate / 10 * 2; var hdrs = new IntPtr[4];
    for (int i = 0; i < hdrs.Length; i++) {
      hdrs[i] = Marshal.AllocHGlobal(size);
      Marshal.StructureToPtr(new Hdr { data = Marshal.AllocHGlobal(bytes), len = (uint)bytes }, hdrs[i], false);
      waveInPrepareHeader(h, hdrs[i], size); waveInAddBuffer(h, hdrs[i], size);
    }
    waveInStart(h); Console.Error.WriteLine("ready");
    var outp = Console.OpenStandardOutput(); var buf = new byte[bytes];
    while (true) {
      foreach (var p in hdrs) {
        var hd = (Hdr)Marshal.PtrToStructure(p, typeof(Hdr));
        if ((hd.flags & 1) == 0) continue;
        Marshal.Copy(hd.data, buf, 0, (int)hd.rec);
        outp.Write(buf, 0, (int)hd.rec); outp.Flush();
        waveInAddBuffer(h, p, size);
      }
      Thread.Sleep(10);
    }
  }
}`;

const SCRIPT = `$ErrorActionPreference='Stop'; Add-Type -TypeDefinition @'\n${WAVE_IN}\n'@; exit [CortexMic]::Run(${RATE})`;

function supported(platform = process.platform) {
  return platform === "win32";
}

// startCapture spawns the recorder. onChunk gets base64 PCM, onReady fires once
// the device is open, onError gets a message if it fails or exits early.
function startCapture({ spawn, onChunk, onReady, onError }) {
  const encoded = Buffer.from(SCRIPT, "utf16le").toString("base64");
  const child = spawn("powershell.exe", ["-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-EncodedCommand", encoded], { windowsHide: true, stdio: ["ignore", "pipe", "pipe"] });
  let stopped = false, stderr = "";
  child.stdout.on("data", (b) => onChunk(b.toString("base64")));
  child.stderr.on("data", (b) => {
    stderr += b.toString();
    if (/\bready\b/.test(stderr) && onReady) { onReady(); onReady = null; }
  });
  child.on("error", (e) => { if (!stopped) onError(e.message); });
  child.on("exit", (code) => { if (!stopped) onError(stderr.replace(/\bready\b/, "").trim() || `microphone recorder exited (${code})`); });
  return { stop() { stopped = true; try { child.kill(); } catch {} } };
}

module.exports = { supported, startCapture, RATE };
