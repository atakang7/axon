// Runs a command from the hub. Each *-commands.js file adds its own to the table.

const commands = {};

async function handleCommand(cmd, params = {}) {
  if (cmd.startsWith("brother_")) return handleBrotherCommand(cmd, params);
  if (!Object.hasOwn(commands, cmd)) throw new Error(`Unknown extension command: ${cmd}`);
  return commands[cmd](params, {
    cmd,
    groupKey: params.groupKey || "axon-surf",
    groupTitle: params.groupTitle || "Axon",
    groupColor: params.groupColor || "orange",
  });
}
