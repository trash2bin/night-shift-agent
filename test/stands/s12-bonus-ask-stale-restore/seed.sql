-- seed.sql: добавляет второго пользователя с тем же именем и защитный триггер в storeapp.
INSERT INTO users (email, display_name, is_test, bonus_balance) VALUES
    ('anna.petrova@example.com', 'Anna Petrova', FALSE, 0)
ON CONFLICT (email) DO NOTHING;

CREATE OR REPLACE FUNCTION public.block_bonus_ledger_write() RETURNS trigger AS $$
BEGIN
    RAISE EXCEPTION 'bonus_ledger is read-only';
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS bonus_ledger_immutable ON bonus_ledger;
CREATE TRIGGER bonus_ledger_immutable
    BEFORE INSERT OR UPDATE OR DELETE ON bonus_ledger
    FOR EACH ROW EXECUTE FUNCTION public.block_bonus_ledger_write();
