-- M9 event wake-up hints (ADR 0010). PostgreSQL NOTIFY is delivered only after
-- the inserting transaction commits (never for a rolled-back one), so a
-- listener learns "there is committed work to look at" without polling. The
-- notification is a hint, not a source of truth: the Worker and SSE streams
-- still read outbox_events / event_feed under their existing locks, cursors
-- and authorization, and keep their timers as the fallback when a listener is
-- disconnected. LISTEN/NOTIFY need no table privileges, so grants are unchanged.

-- One wake-up per inserting statement is enough: the relay drains the whole
-- ready backlog each pass. The payload is empty on purpose.
CREATE FUNCTION notify_outbox_ready() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  PERFORM pg_notify('accp_outbox_ready', '');
  RETURN NULL;
END;
$$;
CREATE TRIGGER outbox_ready_notify AFTER INSERT ON outbox_events
  FOR EACH STATEMENT EXECUTE FUNCTION notify_outbox_ready();

-- Feed rows carry only the project ID so API processes wake just the SSE
-- streams of that project. Project IDs are opaque identifiers (no body or
-- token), and identical payloads in one transaction are coalesced by Postgres.
CREATE FUNCTION notify_event_feed() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  PERFORM pg_notify('accp_event_feed', NEW.project_id);
  RETURN NULL;
END;
$$;
CREATE TRIGGER event_feed_notify AFTER INSERT ON event_feed
  FOR EACH ROW EXECUTE FUNCTION notify_event_feed();
