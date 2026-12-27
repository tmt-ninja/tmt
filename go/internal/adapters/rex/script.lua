-- One Rex connection per driver call. Every answer is {ok=...} or {err=code, msg=...}.
local a = rex.args
local function call(method, args)
  local result, err = rex.call(method, args)
  if err == nil then return result end
  local text = tostring(err)
  error({ code = text:match("code=([%w_]+)") or "unknown" }, 0)
end
local function attach(session) call("session.attach", { session_id = session }) end
local function method(session, block, name, args)
  return call("block.method", { session_id = session, block_id = block, method = name, args = args or {} })
end
local TERMINAL = "com.superlogical.terminal"

-- The session that holds the block, or not_found. A block of another host is not ours.
local function find(block)
  local host = call("server.status", {}).host_id
  for _, s in ipairs(call("session.list", {}).sessions or {}) do
    attach(s.session_id)
    for _, b in ipairs(call("session.list_blocks", { session_id = s.session_id }).blocks or {}) do
      if b.block_id == block and b.host_id == host and b.creator_name == TERMINAL then return s.session_id end
    end
  end
  error({ code = "not_found" }, 0)
end

local ops = {}
function ops.status() return call("server.status", {}) end

function ops.snapshot()
  local status, blocks = call("server.status", {}), {}
  local wanted
  if a.blocks then
    wanted = {}
    for _, id in ipairs(a.blocks) do wanted[id] = true end
  end
  for _, s in ipairs(call("session.list", {}).sessions or {}) do
    -- A session or block can close between the list and its read.
    local open, listed = pcall(function()
      attach(s.session_id)
      return call("session.list_blocks", { session_id = s.session_id }).blocks or {}
    end)
    if not open then
      if type(listed) ~= "table" or (listed.code ~= "session_not_found" and listed.code ~= "not_found") then error(listed, 0) end
      listed = {}
    end
    for _, b in ipairs(listed) do
      if b.host_id == status.host_id and b.creator_name == TERMINAL and (not wanted or wanted[b.block_id]) then
        local read, process = pcall(method, s.session_id, b.block_id, "process")
        if read then
          blocks[#blocks + 1] = { id = b.block_id, session = s.session_id, process = process }
        elseif type(process) ~= "table" or process.code ~= "not_found" then
          error(process, 0)
        end
      end
    end
  end
  return { status = status, blocks = blocks }
end

-- Everything the server holds, or an error: a save made from less would lose
-- members. Only a session that closed after the list is left out.
function ops.layout()
  local status, sessions = call("server.status", {}), {}
  for _, s in ipairs(call("session.list", {}).sessions or {}) do
    local open, read = pcall(function()
      attach(s.session_id)
      local blocks = call("session.list_blocks", { session_id = s.session_id }).blocks
      return { id = s.session_id, view = call("session.view", { session_id = s.session_id }), blocks = blocks }
    end)
    if open then
      sessions[#sessions + 1] = read
    elseif type(read) ~= "table" or read.code ~= "session_not_found" then
      error(read, 0)
    end
  end
  return { status = status, sessions = sessions, creator = TERMINAL }
end

function ops.capture()
  local session = find(a.block)
  local rows = method(session, a.block, "size").rows
  local limit = a.limit
  local first = method(session, a.block, "format", { format = "text", max_bytes = limit })
  if not first.id then return { rows = rows, text = first.content, whole = true } end
  local text, offset = "", math.max(0, first.total - limit)
  repeat
    local part = method(session, a.block, "blob_read", { id = first.id, offset = offset, max_bytes = limit })
    text, offset = text .. part.data, offset + #part.data
  until part.eof or #part.data == 0
  return { rows = rows, text = text, whole = false }
end

-- step tells the caller whether text may have reached the pane.
function ops.input()
  local session = find(a.block)
  local function event(kind, payload)
    call("block.event", { session_id = session, block_id = a.block, event = { type = kind, payload = payload } })
  end
  if a.text ~= "" then
    local pasted, err = pcall(event, "paste", { text = a.text })
    if not pasted then error({ code = "uncertain", cause = err.code }, 0) end
  end
  if a.enter then
    local sent, err = pcall(method, session, a.block, "write", { data = "\r" })
    if not sent then error({ code = "uncertain", cause = err.code }, 0) end
  end
  return {}
end

function ops.overview()
  return { version = call("server.version", {}).rex_version, sessions = call("session.list", {}).sessions or {} }
end

function ops.focus()
  local session = find(a.block)
  if a.caller and a.caller ~= "" then
    local ok, from = pcall(find, a.caller)
    if ok and from ~= session then error({ code = "other_session" }, 0) end
    attach(session)
  end
  local view, previous = call("session.view", { session_id = session }), nil
  for _, w in ipairs(view.windows or {}) do
    if w.window_id == view.active_window_id then previous = w.focused_block_id end
  end
  call("session.focus_block", { session_id = session, block_id = a.block })
  return { previous = previous }
end

-- Closes the block only while it still runs the program that was asked about.
function ops.close()
  local session = find(a.block)
  local child = method(session, a.block, "process").child
  if not child or child.pid ~= a.pid then error({ code = "not_found" }, 0) end
  call("block.close", { session_id = session, block_id = a.block })
  return {}
end

local done, result = pcall(ops[a.op])
if done then return { ok = result } end
if type(result) == "table" then return { err = result.code, cause = result.cause } end
return { err = "script", cause = tostring(result) }
