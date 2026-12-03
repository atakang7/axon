const fs = require('fs');
const path = require('path');
const crypto = require('crypto');

// Raw events are appended verbatim. The UI groups adjacent streaming chunks only.
class EventLedger {
  constructor(directory, session) {
    fs.mkdirSync(directory, { recursive: true });
    this.path = path.join(directory, crypto.createHash('sha256').update(session).digest('hex').slice(0, 24) + '.jsonl');
    this.rows = [];
    this.total = 0;
    this.error = '';
    if (fs.existsSync(this.path)) {
      const fd = fs.openSync(this.path, 'r');
      try {
        const size = fs.fstatSync(fd).size;
        const start = Math.max(0, size - 512 * 1024);
        const buffer = Buffer.alloc(size - start);
        fs.readSync(fd, buffer, 0, buffer.length, start);
        const lines = buffer.toString('utf8').split('\n');
        if (start) lines.shift();
        for (const line of lines) { try { this.group(JSON.parse(line)); } catch {} }
      } finally { fs.closeSync(fd); }
    }
    this.stream = fs.createWriteStream(this.path, { flags: 'a', mode: 0o600 });
    this.stream.on('error', error => { this.error = error.message; });
  }
  group(record) {
    this.total++;
    const last = this.rows.at(-1);
    const streaming = ['token', 'reasoning', 'tool_arg_delta'].includes(record.kind);
    if (streaming && last?.kind === record.kind && last.turn === record.turn && last.tool?.ID === record.tool?.ID) {
      last.chunks = (last.chunks || 1) + 1;
      last.text = ((last.text || '') + (record.text || record.tool?.ArgsDelta || '')).slice(-16000);
      last.lastTime = record.time;
    } else {
      this.rows.push({ ...record, chunks: 1 });
      if (this.rows.length > 1000) this.rows.shift();
    }
  }
  append(event) {
    const record = { ...event, id: crypto.randomUUID(), kind: event.kind || 'unknown', time: event.time || new Date().toISOString() };
    this.group(record);
    this.stream.write(JSON.stringify(record) + '\n');
    return this.rows.at(-1);
  }
  close() { this.stream.end(); }
}
module.exports = { EventLedger };
