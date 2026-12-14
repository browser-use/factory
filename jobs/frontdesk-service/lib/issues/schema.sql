CREATE TABLE IF NOT EXISTS issue (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  title TEXT NOT NULL,
  summary TEXT,
  abuse TEXT,
  severity TEXT NOT NULL CHECK (severity IN ('critical', 'high', 'medium', 'low', 'info')),
  area TEXT,
  category TEXT,
  repo TEXT,
  pr INTEGER CHECK (pr BETWEEN -2147483648 AND 2147483647),
  file TEXT,
  line INTEGER CHECK (line BETWEEN -2147483648 AND 2147483647),
  notes TEXT,
  created_by TEXT NOT NULL,
  created_at TIMESTAMP NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000000Z', 'now')),
  updated_at TIMESTAMP NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000000Z', 'now')),
  type TEXT CHECK (type IN ('bug', 'improvement', 'feature', 'investigation'))
);

CREATE TABLE IF NOT EXISTS review (
  id TEXT NOT NULL PRIMARY KEY,
  source TEXT NOT NULL CHECK (source IN ('live', 'eval')),
  repo TEXT NOT NULL,
  pr INTEGER CHECK (pr BETWEEN -2147483648 AND 2147483647),
  sha TEXT NOT NULL,
  base_sha TEXT,
  status TEXT CHECK (status IN ('done', 'failed', 'superseded')),
  risk TEXT,
  eval_case TEXT,
  variant TEXT,
  queued_at TIMESTAMP,
  started_at TIMESTAMP,
  finished_at TIMESTAMP,
  model TEXT,
  effort TEXT,
  lanes TEXT NOT NULL CHECK (json_type(lanes) = 'array'),
  failed_lanes TEXT NOT NULL CHECK (json_type(failed_lanes) = 'array'),
  check_run_id INTEGER,
  error TEXT,
  pr_title TEXT,
  pr_author TEXT,
  pr_state TEXT CHECK (pr_state IN ('open', 'draft', 'merged', 'closed')),
  pr_url TEXT,
  received_at TIMESTAMP NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000000Z', 'now')),
  updated_at TIMESTAMP NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000000Z', 'now')),
  pr_labels TEXT CHECK (pr_labels IS NULL OR json_type(pr_labels) = 'array'),
  pr_body TEXT,
  pr_created_at TIMESTAMP,
  pr_merged_at TIMESTAMP
);

CREATE TABLE IF NOT EXISTS pull_request (
  repo TEXT NOT NULL,
  pr INTEGER NOT NULL,
  title TEXT NOT NULL,
  author TEXT NOT NULL,
  state TEXT NOT NULL,
  url TEXT NOT NULL,
  labels TEXT NOT NULL CHECK (json_type(labels) = 'array'),
  body TEXT NOT NULL,
  created_at TIMESTAMP NOT NULL,
  merged_at TIMESTAMP,
  updated_at TIMESTAMP NOT NULL,
  PRIMARY KEY (repo, pr)
);
CREATE INDEX IF NOT EXISTS pull_request_updated ON pull_request (repo, updated_at);

CREATE TABLE IF NOT EXISTS deploy (
  repo TEXT NOT NULL,
  tag TEXT NOT NULL,
  sha TEXT NOT NULL,
  deployed_at TIMESTAMP NOT NULL,
  prs TEXT NOT NULL CHECK (json_type(prs) = 'array'),
  received_at TIMESTAMP NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000000Z', 'now')),
  PRIMARY KEY (repo, tag)
);
CREATE INDEX IF NOT EXISTS deploy_at ON deploy (deployed_at);

CREATE TABLE IF NOT EXISTS review_lane (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  review_id TEXT NOT NULL REFERENCES review ON DELETE CASCADE,
  lane TEXT NOT NULL,
  variant TEXT,
  partial BOOLEAN NOT NULL CHECK (partial IN (0, 1)),
  dropped_low_confidence INTEGER CHECK (dropped_low_confidence BETWEEN -2147483648 AND 2147483647),
  model TEXT,
  effort TEXT,
  prompt_hash TEXT,
  rules_hash TEXT,
  started_at TIMESTAMP,
  finished_at TIMESTAMP,
  finder_ms INTEGER CHECK (finder_ms BETWEEN -2147483648 AND 2147483647),
  checkers_ms INTEGER CHECK (checkers_ms BETWEEN -2147483648 AND 2147483647),
  summary TEXT,
  UNIQUE (review_id, lane)
);

CREATE TABLE IF NOT EXISTS review_finding (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  lane_run_id INTEGER NOT NULL REFERENCES review_lane ON DELETE CASCADE,
  position INTEGER NOT NULL CHECK (position BETWEEN -2147483648 AND 2147483647),
  severity TEXT NOT NULL CHECK (severity IN ('critical', 'high', 'medium', 'low', 'info')),
  category TEXT NOT NULL,
  file TEXT NOT NULL,
  line INTEGER CHECK (line BETWEEN -2147483648 AND 2147483647),
  title TEXT NOT NULL,
  scenario TEXT,
  evidence TEXT,
  rule TEXT,
  finder_confidence REAL,
  checker_score INTEGER CHECK (checker_score BETWEEN -32768 AND 32767),
  verdict TEXT,
  reason TEXT,
  kept BOOLEAN NOT NULL CHECK (kept IN (0, 1)),
  inline_comment_id INTEGER,
  fingerprint BLOB,
  abuse TEXT,
  severity_override TEXT CHECK (severity_override IN ('critical', 'high', 'medium', 'low', 'info')),
  type TEXT CHECK (type IN ('bug', 'improvement', 'feature', 'investigation')),
  UNIQUE (lane_run_id, position)
);

CREATE TABLE IF NOT EXISTS review_outcome (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  finding_id INTEGER REFERENCES review_finding ON DELETE CASCADE,
  review_id TEXT REFERENCES review ON DELETE CASCADE,
  label TEXT NOT NULL CHECK (label IN ('fixed', 'will-fix', 'by-design', 'wont-fix', 'pre-existing', 'wrong', 'incident', 'reverted')),
  ref TEXT,
  source TEXT NOT NULL,
  at TIMESTAMP NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000000Z', 'now')),
  note TEXT,
  superseded_at TIMESTAMP,
  by_staff BOOLEAN NOT NULL DEFAULT true CHECK (by_staff IN (0, 1)),
  issue_id INTEGER REFERENCES issue ON DELETE CASCADE,
  CHECK ((finding_id IS NOT NULL) + (review_id IS NOT NULL) + (issue_id IS NOT NULL) = 1)
);

CREATE TABLE IF NOT EXISTS issue_state (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  finding_id INTEGER UNIQUE REFERENCES review_finding ON DELETE CASCADE,
  issue_id INTEGER UNIQUE REFERENCES issue ON DELETE CASCADE,
  status TEXT NOT NULL CHECK (status IN ('backlog', 'todo', 'in_progress', 'in_review', 'done', 'canceled', 'duplicate')),
  ref TEXT,
  note TEXT,
  set_by TEXT NOT NULL,
  set_at TIMESTAMP NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000000Z', 'now')),
  CHECK ((finding_id IS NOT NULL) + (issue_id IS NOT NULL) = 1)
);

CREATE TABLE IF NOT EXISTS issue_state_history (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  finding_id INTEGER REFERENCES review_finding ON DELETE CASCADE,
  issue_id INTEGER REFERENCES issue ON DELETE CASCADE,
  status TEXT NOT NULL CHECK (status IN ('backlog', 'todo', 'in_progress', 'in_review', 'done', 'canceled', 'duplicate')),
  at TIMESTAMP NOT NULL,
  set_by TEXT NOT NULL,
  source TEXT NOT NULL DEFAULT 'live' CHECK (source IN ('live', 'audit', 'state')),
  CHECK ((finding_id IS NOT NULL) + (issue_id IS NOT NULL) = 1)
);

CREATE INDEX IF NOT EXISTS review_repo_pr ON review (repo, pr);
CREATE INDEX IF NOT EXISTS review_sha ON review (sha);
CREATE INDEX IF NOT EXISTS review_finished_at ON review (finished_at);
CREATE INDEX IF NOT EXISTS review_finding_typed ON review_finding (id) WHERE type IS NOT NULL;
CREATE INDEX IF NOT EXISTS review_outcome_finding ON review_outcome (finding_id);
CREATE INDEX IF NOT EXISTS review_outcome_review ON review_outcome (review_id);
CREATE UNIQUE INDEX IF NOT EXISTS review_outcome_current_finding ON review_outcome (finding_id) WHERE superseded_at IS NULL AND finding_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS review_outcome_current_review ON review_outcome (review_id) WHERE superseded_at IS NULL AND review_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS review_outcome_current_issue ON review_outcome (issue_id) WHERE superseded_at IS NULL AND issue_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS issue_state_history_at ON issue_state_history (at);
CREATE INDEX IF NOT EXISTS issue_state_history_issue ON issue_state_history (issue_id, at) WHERE issue_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS issue_state_history_finding ON issue_state_history (finding_id, at) WHERE finding_id IS NOT NULL;
