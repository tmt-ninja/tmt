-- A message has its entry from the moment when it is sent. Those that still wait
-- at the upgrade get one now: nobody took them, saw them or answered them. They
-- stand as the newest, since the order is the row number. A message that was
-- handed over but never matched to a turn gets none: its place is not known.
INSERT INTO capture_entries(identity_id,kind,request_id,source,delivery,created_ms)
 SELECT a.recipient_identity_id,'input',a.request_id,'incoming','pending',a.prepared_at_ms
 FROM request_attempts a JOIN identities i ON i.id=a.recipient_identity_id AND i.retired_at_ms IS NULL
 WHERE a.request_kind='request' AND a.route_kind='inbox' AND a.status IN ('prepared','sending','queued')
  AND a.wake_state IN ('not_attempted','unavailable')
  AND a.recipient_attention_acknowledged_revision<a.recipient_attention_revision
  AND a.response_submitted_at_ms IS NULL AND a.withdrawn_at_ms IS NULL
  AND NOT EXISTS (SELECT 1 FROM identity_metadata m WHERE m.identity_id=i.id AND m.key='user' AND m.value='true')
  AND NOT EXISTS (SELECT 1 FROM request_passthrough p WHERE p.request_id=a.request_id)
  AND NOT EXISTS (SELECT 1 FROM request_turns t WHERE t.request_id=a.request_id)
  AND NOT EXISTS (SELECT 1 FROM capture_entries e WHERE e.kind='input' AND e.request_id=a.request_id)
 ORDER BY a.prepared_at_ms,a.request_id;
