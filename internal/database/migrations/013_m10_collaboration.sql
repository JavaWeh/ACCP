-- F13 (M10): add CONTEXT_DRIFT to the per-user notification projection so Task
-- Owners receive an in-app notification when a Context pinned by an open task
-- publishes a newer version (M07). Active Run snapshots remain immutable; the
-- notification only alerts the Owner to review and explicitly update inputs.
ALTER TABLE notifications DROP CONSTRAINT IF EXISTS notifications_type_check;
ALTER TABLE notifications ADD CONSTRAINT notifications_type_check
  CHECK (type IN (
    'TASK_ASSIGNED',
    'REVIEW_REQUIRED',
    'APPROVAL_PENDING',
    'TASK_BLOCKED',
    'COMMENT_MENTION',
    'CONTEXT_DRIFT'
  ));
