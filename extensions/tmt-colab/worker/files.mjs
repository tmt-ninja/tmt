import { authenticate } from './tabs.mjs';
import { pieceSize } from './bridge.mjs';
const max = 8 << 20;

export async function upload(page, db, r, req, secret, refuse) {
  const guest = r.op === 'upload';
  const name = guest ? decodeURIComponent(req.headers.get('X-Colab-Name') ?? '') : '';
  const digest = req.headers.get('X-Content-SHA256') ?? '';
  if (!req.body || !/^[a-f0-9]{64}$/.test(digest) || (guest && (!name || name.length > 255)))
    throw refuse(400, 'INVALID');
  const length = req.headers.has('Content-Length')
    ? Number(req.headers.get('Content-Length'))
    : null;
  if (length !== null && (!Number.isSafeInteger(length) || length < 1))
    throw refuse(400, 'INVALID');
  if (length > max) throw refuse(413, 'CAPACITY');
  if (page.uploading) return refuse(503, 'BUSY');
  const generation = page.generation;
  const until = Date.now() + 30000;
  function check() {
    if (
      page.env.CLOSED === 'true' ||
      generation !== page.generation ||
      (guest && !authenticate(db, r.id, secret)?.edit)
    )
      throw refuse(401, 'SHARE_ENDED');
    if (Date.now() >= until) throw refuse(408, 'INVALID');
  }
  page.uploading = true;
  const token = crypto.randomUUID();
  let reader,
    started = false,
    timer;
  try {
    if (!guest && !db.live()) await page.ctx.storage.setAlarm(Date.now() + 86400000);
    check();
    db.expire();
    started = db.begin(guest);
    if (!started) return refuse(409, 'SHARE_EXISTS');
    const room = db.available(r.id, guest, r.file);
    if (room.digest && (room.digest !== digest || (length !== null && length !== room.bytes)))
      throw refuse(409, 'SHARE_EXISTS');
    if (!room.bytes || length > room.bytes) throw refuse(409, 'FILES_FULL');
    const stream = new crypto.DigestStream('SHA-256');
    const writer = stream.getWriter();
    const parts = [];
    let size = 0;
    reader = req.body.getReader({ mode: 'byob' });
    timer = setTimeout(() => reader.cancel().catch(() => {}), 30000);
    for (;;) {
      // One extra byte distinguishes EOF from an overrun without staging it.
      const next = Math.min(pieceSize, (length ?? room.bytes) - size + 1);
      const { value, done } = await reader.readAtLeast(next, new Uint8Array(next));
      check();
      if (done) break;
      size += value.length;
      if (size > max) throw refuse(413, 'CAPACITY');
      if (length !== null && size > length) throw refuse(400, 'INVALID');
      if (size > room.bytes) throw refuse(409, 'FILES_FULL');
      await writer.write(value);
      check();
      const piece = db.piece(r.id, 'seal', r.file, value);
      db.rows('INSERT INTO chunks VALUES(?,?,?)', token, parts.length, piece.data);
      parts.push(JSON.parse(piece.descriptor));
      value.buffer.transfer(0);
      piece.data.buffer.transfer(0);
    }
    await writer.close();
    check();
    const hash = new Uint8Array(await stream.digest).toHex();
    check();
    if (!size || (length !== null && size !== length) || hash !== digest)
      throw refuse(400, 'INVALID');
    return page.finish(db, r, { ...r, secret, token, size, parts, hash, name });
  } finally {
    clearTimeout(timer);
    page.uploading = false;
    if (started && db.has('chunks'))
      db.rows(
        'DELETE FROM chunks WHERE object=? AND NOT EXISTS(SELECT 1 FROM uploads WHERE token=?)',
        token,
        token
      );
  }
}

export function download(page, db, r, result, headers) {
  const [token, descriptor, size, hash] = db.rows(
    'SELECT token,manifest,size,digest FROM uploads WHERE id=?',
    r.file
  )[0];
  function open(part, raw) {
    const data = db.rows('SELECT bytes FROM chunks WHERE object=? AND part=?', token, part)[0][0];
    return db.piece(r.id, 'open', r.file, new Uint8Array(data), raw).data;
  }
  if (JSON.parse(descriptor).objectId !== result.object) throw Error();
  const index = JSON.parse(new TextDecoder().decode(open(-1, descriptor)));
  if (
    index.size !== size ||
    index.hash !== hash ||
    index.file !== r.file ||
    index.parts.length !== Math.ceil(size / pieceSize)
  )
    throw Error();
  let next = 0;
  const until = Date.now() + 30000;
  const stream = new ReadableStream({
    type: 'bytes',
    pull(controller) {
      // No await between the live check, opening one piece and handing it off.
      if (
        Date.now() >= until ||
        !db.rows('SELECT 1 FROM page WHERE id=? AND revision=?', r.id, result.revision).length
      )
        throw Error('Page changed');
      if (
        r.op === 'download' &&
        (page.env.CLOSED === 'true' ||
          !db.rows(
            "SELECT 1 FROM addresses WHERE id=? AND kind='browser' AND ended=0",
            result.address
          ).length)
      )
        throw Error('Ended');
      const data = open(next, JSON.stringify(index.parts[next]));
      if (data.length !== Math.min(pieceSize, size - next * pieceSize))
        throw Error('Incomplete file');
      controller.enqueue(data);
      if (++next === index.parts.length) controller.close();
    },
  });
  return new Response(stream, {
    headers: {
      ...headers('application/octet-stream'),
      'Content-Disposition': 'attachment',
      'X-Content-SHA256': hash,
    },
  });
}
