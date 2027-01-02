// Axon's daemons can run on other machines but not on this one; the
// Environment card then offers to install one here.
const childProcess = require("child_process");

const { errorMessage } = require("../editor");

class EnvOffer {
  constructor(chat) {
    this.chat = chat;
    this.checked = false;
  }

  check(executable) {
    this.executable = executable;
    if (this.checked) return;
    this.checked = true;
    this.axonEnv(["offer", "-json"], 10000, (error, out) => {
      if (error) return this.log("offer", errorMessage(error));
      try {
        const offer = JSON.parse(out || "{}");
        if (offer.others?.length) this.show({ envOffer: { names: offer.others.map((e) => e.name), folder: offer.folder } });
      } catch (e) { this.log("offer", `unreadable answer: ${errorMessage(e)}`); }
    });
  }

  // Runs the user's choice and shows what axon said in place of the offer.
  answer(install) {
    const choice = install ? "install" : "decline";
    this.show({ envOffer: null, envNote: install ? "Installing axon env…" : "" });
    this.axonEnv([choice], 30000, (error, out, errOut) => {
      const said = (error ? errOut || errorMessage(error) : out).trim();
      this.log(choice, said);
      this.show({ envNote: install ? said : "" });
    });
  }

  axonEnv(args, timeout, done) {
    try {
      childProcess.execFile(this.executable, ["env", ...args], { windowsHide: true, timeout }, (error, out, errOut) => done(error, String(out || ""), String(errOut || "")));
    } catch (error) { done(error, "", ""); }
  }

  show(fields) {
    Object.assign(this.chat.meta, fields);
    this.chat.postMeta();
  }

  log(what, text) { this.chat.output.appendLine(`axon env ${what}: ${text}`); }
}

module.exports = { EnvOffer };
