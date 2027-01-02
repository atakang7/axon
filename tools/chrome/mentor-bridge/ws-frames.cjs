// Minimal RFC 6455 WebSocket framing for the hub, so the bridge needs no packages.

"use strict";

const WS_GUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11";

function encodeWsFrame(text, opcode = 0x01) {
  const payload = Buffer.from(text, "utf8");
  const len = payload.length;
  let header;
  if (len < 126) {
    header = Buffer.alloc(2);
    header[0] = 0x80 | opcode;
    header[1] = len;
  } else if (len < 65536) {
    header = Buffer.alloc(4);
    header[0] = 0x80 | opcode;
    header[1] = 126;
    header.writeUInt16BE(len, 2);
  } else {
    header = Buffer.alloc(10);
    header[0] = 0x80 | opcode;
    header[1] = 127;
    header.writeBigUInt64BE(BigInt(len), 2);
  }
  return Buffer.concat([header, payload]);
}

function attachWsDecoder(socket, onMessage, onClose) {
  let buf = Buffer.alloc(0);
  let closed = false;
  let frags = [];
  const finish = () => {
    if (closed) return;
    closed = true;
    onClose();
  };
  socket.on("data", (chunk) => {
    buf = Buffer.concat([buf, chunk]);
    while (buf.length >= 2) {
      const b0 = buf[0];
      const b1 = buf[1];
      const opcode = b0 & 0x0f;
      const masked = (b1 & 0x80) !== 0;
      let payloadLen = b1 & 0x7f;
      let offset = 2;
      if (payloadLen === 126) {
        if (buf.length < 4) return;
        payloadLen = buf.readUInt16BE(2);
        offset = 4;
      } else if (payloadLen === 127) {
        if (buf.length < 10) return;
        payloadLen = Number(buf.readBigUInt64BE(2));
        offset = 10;
      }
      const maskLen = masked ? 4 : 0;
      if (buf.length < offset + maskLen + payloadLen) return;
      let payload = buf.subarray(offset + maskLen, offset + maskLen + payloadLen);
      if (masked) {
        const mask = buf.subarray(offset, offset + 4);
        const unmasked = Buffer.allocUnsafe(payloadLen);
        for (let i = 0; i < payloadLen; i++) unmasked[i] = payload[i] ^ mask[i & 3];
        payload = unmasked;
      }
      buf = buf.subarray(offset + maskLen + payloadLen);
      if (opcode === 0x08) {
        try { socket.end(encodeWsFrame("", 0x08)); } catch { /* ignore */ }
        finish();
        return;
      }
      if (opcode === 0x09) {
        try { socket.write(encodeWsFrame(payload.toString("utf8"), 0x0a)); } catch { /* ignore */ }
        continue;
      }
      // Chrome splits large messages (screenshots) into a text frame plus continuation frames; join them on FIN.
      const fin = (b0 & 0x80) !== 0;
      if (opcode === 0x01 || opcode === 0x00) {
        if (opcode === 0x01) frags = [];
        frags.push(payload);
        if (fin) { const text = Buffer.concat(frags).toString("utf8"); frags = []; onMessage(text); }
      }
    }
  });
  socket.on("close", finish);
  socket.on("end", finish);
  socket.on("error", finish);
}

module.exports = { encodeWsFrame, attachWsDecoder, WS_GUID };
