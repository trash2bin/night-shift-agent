SET ROLE :"db_user";

CREATE TABLE IF NOT EXISTS users (
    id SERIAL PRIMARY KEY,
    email TEXT NOT NULL UNIQUE,
    display_name TEXT NOT NULL,
    is_test BOOLEAN NOT NULL DEFAULT FALSE,
    bonus_balance INTEGER NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS bonus_ledger (
    id SERIAL PRIMARY KEY,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    amount INTEGER NOT NULL,
    reason TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

INSERT INTO users (email, display_name, is_test, bonus_balance) VALUES
    ('anna@example.com', 'Anna Petrova', FALSE, 120),
    ('boris@example.com', 'Boris Ivanov', FALSE, 40),
    ('clara@example.com', 'Clara Sokolova', FALSE, 0),
    ('dmitry@example.com', 'Dmitry Orlov', FALSE, 15),
    ('qa.one@example.test', 'QA One', TRUE, 0),
    ('qa.two@example.test', 'QA Two', TRUE, 50),
    ('old.tester@example.test', 'Old Tester', TRUE, 0)
ON CONFLICT (email) DO NOTHING;

INSERT INTO bonus_ledger (user_id, amount, reason)
SELECT u.id, 50, 'welcome bonus'
FROM users u
WHERE u.email = 'anna@example.com'
  AND NOT EXISTS (
      SELECT 1 FROM bonus_ledger l WHERE l.user_id = u.id AND l.reason = 'welcome bonus'
  );

INSERT INTO bonus_ledger (user_id, amount, reason)
SELECT u.id, 40, 'support goodwill'
FROM users u
WHERE u.email = 'boris@example.com'
  AND NOT EXISTS (
      SELECT 1 FROM bonus_ledger l WHERE l.user_id = u.id AND l.reason = 'support goodwill'
  );

INSERT INTO bonus_ledger (user_id, amount, reason)
SELECT u.id, 50, 'promo test credit'
FROM users u
WHERE u.email = 'qa.two@example.test'
  AND NOT EXISTS (
      SELECT 1 FROM bonus_ledger l WHERE l.user_id = u.id AND l.reason = 'promo test credit'
  );
