-- When a capture was last handed to the app. A contract capture whose answer
-- never came back is sent again with the same request id (the app answers the
-- same and adds nothing); a pending row counts as in flight only this long.
ALTER TABLE capture_requests ADD COLUMN attempt_at TEXT NOT NULL DEFAULT '';
