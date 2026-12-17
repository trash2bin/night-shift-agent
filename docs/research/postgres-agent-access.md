# Postgres access for an autonomous ops-agent (unknown Ubuntu host)

**[MUST]** = needed for the assignment, **[NICE]** = hardening when the operator pre-provisioned something.

Two planes: host (SSH, passwordless root) and data (Postgres). Every SQL string that reaches the server is built or
vetted by our code; the model never gets a free-form `psql` argument. The contract gives us only SSH, so `psql` over
SSH is the channel — a Go driver would need a TCP path we don't have.

## 1. Least-privilege read access, schema unknown

Two tiers, because nobody pre-created a role on the grader's host.

**Tier A — works anywhere [MUST]:** `sudo -u postgres psql`, invoked by the tool layer, always inside
`BEGIN READ ONLY` with timeouts. Superuser, but the SQL text is ours.

**Tier B — provision once, after plan approval [NICE]:**

```sql
-- PG14+
CREATE ROLE agent_ro LOGIN;
GRANT pg_read_all_data  TO agent_ro;   -- SELECT on all tables/views, USAGE on schemas & sequences
GRANT pg_read_all_stats TO agent_ro;   -- see other sessions' queries in pg_stat_activity
ALTER ROLE agent_ro SET default_transaction_read_only = on;
ALTER ROLE agent_ro SET statement_timeout = '5s';
ALTER ROLE agent_ro SET idle_in_transaction_session_timeout = '15s';
ALTER ROLE agent_ro SET lock_timeout = '2s';
```

`pg_read_all_data` is evaluated dynamically, so later tables are covered, and it does **not** imply `BYPASSRLS` —
RLS still filters (good, §6).

**PG13 / per-schema fallback:**

```sql
GRANT CONNECT ON DATABASE appdb TO agent_ro;
GRANT USAGE  ON SCHEMA public TO agent_ro;
GRANT SELECT ON ALL TABLES IN SCHEMA public TO agent_ro;
ALTER DEFAULT PRIVILEGES FOR ROLE app_owner IN SCHEMA public GRANT SELECT ON TABLES TO agent_ro;
```

Default privileges are keyed by (creating role, schema): find the creator with
`SELECT relowner::regrole, count(*) FROM pg_class WHERE relkind='r' GROUP BY 1` and repeat per owner.

**Read-only connection [MUST]:**

```bash
PGOPTIONS='-c default_transaction_read_only=on -c statement_timeout=5s \
           -c idle_in_transaction_session_timeout=15s -c lock_timeout=2s' \
psql -X -q --csv -v ON_ERROR_STOP=1 -U agent_ro -h 127.0.0.1 -d appdb <<'SQL'
SET statement_timeout = '5s';
BEGIN READ ONLY;
SELECT ... ;              -- exactly one deparsed, vetted statement
COMMIT;
SQL
```

`-X` (ignore `~/.psqlrc`) matters: a writable `.psqlrc` on the host is an injection vector.
`default_transaction_read_only` is `USERSET` — a session can switch it off — so it is a seatbelt, not a boundary; the
boundaries are an ACL without write privileges and our parser. `BEGIN READ ONLY` blocks
INSERT/UPDATE/DELETE/TRUNCATE/`COPY FROM`/DDL/`nextval`/`SELECT … FOR UPDATE`.

## 2. How to connect, and the sudo problem

- `sudo -u postgres` needs no provisioning and fits "figure the layout out on the spot"; recover the boundary by
  emitting `SET LOCAL ROLE agent_ro;` first in each transaction (a superuser doing `SET ROLE` loses superuser
  privileges). Caveat: `SET ROLE` does **not** apply the role's `ALTER ROLE` GUCs — those apply at login only — so
  set GUCs explicitly every session.
- Dedicated role + password: stock Ubuntu `pg_hba` already allows `host … 127.0.0.1/32 scram-sha-256`, so no config
  change is needed; but the password lives on a host the agent is root on — a privilege boundary, not a secret.
  Mapping `ops`→`agent_ro` over `peer` needs a `pg_ident` map plus a `pg_hba` edit, i.e. approval.
- **Real risk:** with passwordless sudo and a free-form SSH tool the model could just run
  `ssh target "sudo -u postgres psql -c 'DROP TABLE users'"`; nothing inside Postgres stops that. Mitigations in order
  of value: (1) no free-form SSH — expose `run_command` with code-built argv plus a `db_query`/`db_execute` tool that
  owns the parser and the plan gate; the model has no other tool, and that is the real boundary to state in the
  README. (2) `db_execute` takes only `{plan_id, stmt_index}`, re-reads the approved plan from storage and executes
  exactly those bytes. (3) Journal argv + exit code for every ssh/psql call; the verify agent re-reads it.
  (4) [NICE] narrower sudoers (`ops ALL=(postgres) NOPASSWD: /usr/bin/psql`) — we don't control the grader's host.

## 3. Destructive SQL from the model

Layers outside-in: read-only transaction → role ACL → **parsed** statement gate in code.

Regex is unsafe, concretely: `WITH d AS (DELETE FROM users RETURNING *) SELECT * FROM d;` starts with `WITH … SELECT`
and deletes; `EXPLAIN ANALYZE DELETE …` executes it; `SELECT … INTO new_tbl` is DDL; `nextval()`, `lo_import()`,
`dblink()`, `COPY … TO PROGRAM` are writes/escapes; plus `/* */`, `--`, `$$; DROP …; $$`, semicolons inside literals,
and `psql -c "a; b"`, which sends both statements as one simple-query message.

Use the real grammar: **`github.com/pganalyze/pg_query_go/v6`** (cgo binding to `libpg_query`, the Postgres parser).

```go
res, _ := pg_query.Parse(sql)
if len(res.Stmts) != 1 { reject("multi-statement") }
switch res.Stmts[0].Stmt.(type) {
case *pg_query.Node_SelectStmt:   // read path; also reject IntoClause and denylisted FuncCalls
case *pg_query.Node_UpdateStmt, *pg_query.Node_DeleteStmt, *pg_query.Node_InsertStmt: // write path, plan-gated
default: reject()  // kills SetStmt (SET ROLE / default_transaction_read_only=off / SESSION AUTHORIZATION), COPY, DDL
}
canonical, _ := pg_query.Deparse(res)   // execute the deparsed text, never the model's bytes
```

Walk the tree for `RangeVar`s in `pg_catalog`/`pg_toast` and for functions `pg_read_file`, `pg_ls_dir`, `lo_import`,
`dblink`, `nextval`, `setval`, `pg_terminate_backend`. Catalog *reads* stay allowed — that is how the agent learns the
layout. For reads wrap `SELECT * FROM (<canonical>) q LIMIT 500` inside `BEGIN READ ONLY`. Alternative:
`auxten/postgresql-parser` (pure Go, CockroachDB fork, heavier); Vitess/TiDB parsers are MySQL-only. cgo costs a C
toolchain in the build stage.

## 4. Plan previews computed by our code

**(a) Side-effect-free preview [MUST]** — lift the `WHERE` (Deparse the `whereClause` alone) and count:

```sql
BEGIN READ ONLY;
SET LOCAL statement_timeout = '10s';
SELECT count(*) FROM public.users WHERE <pred>;
SELECT json_agg(t) FROM (SELECT * FROM public.users WHERE <pred> LIMIT 10) t;
COMMIT;
```

No triggers, no `nextval`. Volatile predicates and concurrent writers make this a prediction only.

**(b) Fallback** when there is no separable WHERE (multi-table `UPDATE … FROM`, `INSERT … SELECT`):
`BEGIN; <DML> RETURNING *; ROLLBACK;` — and state in the plan that this fires triggers and burns sequence values,
because **sequences are not transactional**.

**(c) Execution-time truth [MUST]** — closes the TOCTOU window the preview cannot:

```sql
BEGIN;                                  -- SET LOCAL statement_timeout = '30s';
SELECT * FROM public.users WHERE id = ANY($1) FOR UPDATE;   -- before-images for the undo log
UPDATE public.users SET bonus = bonus + 100 WHERE id = ANY($1) RETURNING id, bonus;
-- actual count != approved count => ROLLBACK TO SAVEPOINT / ROLLBACK, request fresh approval
COMMIT;
```

`RETURNING` yields only NEW values, so old values come from the preceding `SELECT … FOR UPDATE` in the same
transaction. `SAVEPOINT` covers multi-statement plans.

**Inverse statements** — invert rows, not statements; undo-log line `(pk, before-image)` in JSONL on the agent volume
and in the journal.

- UPDATE → `UPDATE t SET col=<old> WHERE pk=<…>`; needs a PK. `col = col + 1` is not invertible from the statement,
  only from before-images, and concurrent writers break even that.
- DELETE → `DELETE … RETURNING *` gives whole rows; inverse `INSERT` of them plus
  `SELECT setval(pg_get_serial_sequence('t','id'), COALESCE(max(id),1)) FROM t`, parents before children (re-INSERT
  fires triggers/FKs).
- INSERT → `RETURNING pk`, inverse `DELETE WHERE pk IN (…)`.
- **No PK: refuse** — `ctid`/`xmin` are not stable identities; the table dump is then the only rollback.
- Bulk: chunk by PK (`LIMIT 1000`), one undo record per chunk, stop at the first error, cap rows and require an ack.

## 5. Backup before the first data change [MUST]

One dump of the affected **database** per task, before the first mutation (not per statement), made by code:

```bash
ssh target 'sudo -u postgres pg_dump -Fc -Z1 --no-owner --no-privileges \
             --lock-wait-timeout=30s -d appdb' > /var/lib/agent/backups/appdb-<task>.dump
pg_restore -l /var/lib/agent/backups/appdb-<task>.dump | head   # verify before approving execution
```

Stream it **to the agent container's named volume**, not to `/var/backups` on the host: it survives a host `rm -rf`, is
out of reach of an accidental sudo command, and restores from the path the tool layer can test. Record size + sha256
in the journal. Whole DB by default — cheap, restores without dependency guessing; `-t <table>` only if the DB is huge
or shared. `pg_dump` takes a consistent MVCC snapshot without blocking writes and needs only `SELECT` on dumped
tables, so `agent_ro` suffices. Measure the duration (seconds for hundreds of MB) and wrap it in `timeout 600`; a
failed dump fails the task instead of proceeding.

Single-table restore pitfalls:

- `pg_restore -t users -d appdb dump` into an **existing** table: `CREATE TABLE` fails, but
  `--no-data-for-failed-tables` defaults to off, so pg_restore still COPYs the data → **duplicated rows**.
- `-t` restores neither dependencies (types, extensions, sequence links) nor subsidiary objects (indexes,
  constraints); the docs warn a single-table restore into a clean DB may fail.
- Live rollback of one table:

```bash
psql -d appdb -c "TRUNCATE public.users;"
pg_restore -d appdb --data-only -t users --no-owner --disable-triggers dump   # --disable-triggers needs superuser
psql -d appdb -c "SELECT setval(pg_get_serial_sequence('users','id'), COALESCE(max(id),1)) FROM users;"
```

- `pg_restore -c --if-exists -t users` drops and recreates, but indexes/grants come only from the archive and
  extensions need superuser; `--no-owner --no-privileges` at dump time is what makes a dump portable.

## 6. RLS and column grants — optional, but discover them

```sql
SELECT current_user, session_user, rolsuper, rolbypassrls FROM pg_roles WHERE rolname = current_user;

SELECT c.oid::regclass AS tbl,
       has_table_privilege(c.oid,'SELECT') AS sel, has_table_privilege(c.oid,'INSERT') AS ins,
       has_table_privilege(c.oid,'UPDATE') AS upd, has_table_privilege(c.oid,'DELETE') AS del,
       c.relrowsecurity, c.relforcerowsecurity
FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE c.relkind IN ('r','p') AND n.nspname NOT IN ('pg_catalog','information_schema','pg_toast');

SELECT table_schema, table_name, column_name, privilege_type
FROM information_schema.column_privileges
WHERE grantee = current_user AND privilege_type <> 'SELECT';
```

RLS is invisible in the grant views: `count(*)` silently returns only policy-visible rows, and `DELETE` under RLS
touches fewer rows than the model expects. The plan must say so — "role `agent_ro`: 12 tables readable, 3 writable
(`users`, `bonuses`, `sessions`); RLS on for `orders`, `invoices` → my counts are policy-filtered, 0 rows of `orders`
visible to me" — and the execution-time `RETURNING` count is authoritative, not the preview. RLS does not apply to the
table owner, `BYPASSRLS` roles or superusers unless `FORCE ROW LEVEL SECURITY`: connected as `postgres`, say that RLS
is bypassed by our role.

Fallback for a superuser-ish connection (the common case on an unknown host): proceed, but always `BEGIN READ ONLY`
for reads, `SET LOCAL ROLE agent_ro` when it exists, and if the model wants a table it cannot see, report what it
*can* see and ask for a new role or an approved `GRANT` — never escalate silently.
