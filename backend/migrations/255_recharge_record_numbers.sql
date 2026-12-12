-- Shared, durable hourly numbering for payment and redeem recharge history.
CREATE TABLE IF NOT EXISTS recharge_number_counters (
    hour_start TIMESTAMP WITHOUT TIME ZONE PRIMARY KEY,
    last_value BIGINT NOT NULL CHECK (last_value > 0)
);

CREATE TABLE IF NOT EXISTS recharge_record_numbers (
    source VARCHAR(10) NOT NULL CHECK (source IN ('payment', 'redeem')),
    source_id BIGINT NOT NULL,
    number VARCHAR(40) NOT NULL UNIQUE,
    PRIMARY KEY (source, source_id)
);

CREATE OR REPLACE FUNCTION assign_recharge_record_number(
    p_source VARCHAR, p_source_id BIGINT, p_recharged_at TIMESTAMPTZ
) RETURNS TEXT LANGUAGE plpgsql AS $$
DECLARE
    v_number TEXT;
    v_hour TIMESTAMP WITHOUT TIME ZONE;
    v_sequence BIGINT;
BEGIN
    -- Idempotency across concurrent calls for one source record, including
    -- backfill and fulfillment retries. The lock is released with the transaction.
    PERFORM pg_advisory_xact_lock(hashtextextended('recharge_number:' || p_source || ':' || p_source_id::TEXT, 0));
    SELECT number INTO v_number FROM recharge_record_numbers
        WHERE source = p_source AND source_id = p_source_id;
    IF FOUND THEN
        RETURN v_number;
    END IF;

    -- Fixed UTC+8 business hour, independent of the session/server timezone.
    v_hour := date_trunc('hour', (p_recharged_at AT TIME ZONE 'UTC') + INTERVAL '8 hours');
    INSERT INTO recharge_number_counters (hour_start, last_value)
        VALUES (v_hour, floor(random() * 20)::BIGINT + 1)
        ON CONFLICT (hour_start) DO UPDATE
        SET last_value = recharge_number_counters.last_value + 1
        RETURNING last_value INTO v_sequence;

    -- lpad's width grows with the sequence, so 999 -> 1000 is never truncated.
    v_number := 'SC' || to_char(v_hour, 'YYMMDDHH24') ||
        lpad(v_sequence::TEXT, greatest(3, length(v_sequence::TEXT)), '0');
    INSERT INTO recharge_record_numbers (source, source_id, number)
        VALUES (p_source, p_source_id, v_number);
    RETURN v_number;
END;
$$;

CREATE OR REPLACE FUNCTION record_redeem_recharge_number() RETURNS TRIGGER LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.type = 'balance' AND NEW.value > 0 AND NEW.status = 'used'
        AND NEW.used_by IS NOT NULL AND NEW.used_at IS NOT NULL
        AND NOT EXISTS (
            SELECT 1 FROM payment_orders p
            WHERE p.user_id = NEW.used_by AND p.recharge_code = NEW.code
        ) THEN
        PERFORM assign_recharge_record_number('redeem', NEW.id, NEW.used_at);
    END IF;
    RETURN NEW;
END;
$$;

CREATE OR REPLACE FUNCTION record_payment_recharge_number() RETURNS TRIGGER LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.order_type = 'balance' AND (NEW.completed_at IS NOT NULL OR NEW.status = 'COMPLETED') THEN
        PERFORM assign_recharge_record_number('payment', NEW.id, COALESCE(NEW.completed_at, NEW.paid_at, NEW.created_at));
    END IF;
    RETURN NEW;
END;
$$;

-- Install triggers before the backfill. Their table locks keep concurrent
-- fulfillment from racing the chronological migration, all in one transaction.
DROP TRIGGER IF EXISTS redeem_recharge_number ON redeem_codes;
CREATE TRIGGER redeem_recharge_number
    AFTER INSERT OR UPDATE OF status, used_by, used_at, type, value ON redeem_codes
    FOR EACH ROW EXECUTE FUNCTION record_redeem_recharge_number();

DROP TRIGGER IF EXISTS payment_recharge_number ON payment_orders;
CREATE TRIGGER payment_recharge_number
    AFTER INSERT OR UPDATE OF status, completed_at, paid_at, order_type ON payment_orders
    FOR EACH ROW EXECUTE FUNCTION record_payment_recharge_number();

-- Assign historical records oldest first. Internal payment redeem codes share
-- their payment's recharge event and must not consume a separate sequence.
DO $$
DECLARE
    r RECORD;
BEGIN
    FOR r IN
        SELECT source, id, recharged_at FROM (
            SELECT 'payment'::VARCHAR AS source, p.id,
                COALESCE(p.completed_at, p.paid_at, p.created_at) AS recharged_at
            FROM payment_orders p
            WHERE p.order_type = 'balance' AND (p.completed_at IS NOT NULL OR p.status = 'COMPLETED')
            UNION ALL
            SELECT 'redeem'::VARCHAR AS source, c.id, c.used_at AS recharged_at
            FROM redeem_codes c
            WHERE c.type = 'balance' AND c.value > 0 AND c.status = 'used'
                AND c.used_by IS NOT NULL AND c.used_at IS NOT NULL
                AND NOT EXISTS (
                    SELECT 1 FROM payment_orders p
                    WHERE p.user_id = c.used_by AND p.recharge_code = c.code
                )
        ) history ORDER BY recharged_at, source, id
    LOOP
        PERFORM assign_recharge_record_number(r.source, r.id, r.recharged_at);
    END LOOP;
END;
$$;
