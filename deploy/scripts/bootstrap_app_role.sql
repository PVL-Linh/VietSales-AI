BEGIN;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'vietsales_app') THEN
        CREATE ROLE vietsales_app
            LOGIN
            NOCREATEDB
            NOCREATEROLE
            NOINHERIT
            NOBYPASSRLS;
    ELSE
        ALTER ROLE vietsales_app
            LOGIN
            NOCREATEDB
            NOCREATEROLE
            NOINHERIT
            NOBYPASSRLS;
    END IF;
END
$$;

ALTER ROLE vietsales_app WITH PASSWORD :'app_password';

DO $$
BEGIN
    EXECUTE format('GRANT CONNECT ON DATABASE %I TO vietsales_app', current_database());
    EXECUTE format(
        'ALTER DEFAULT PRIVILEGES FOR ROLE %I IN SCHEMA public GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO vietsales_app',
        current_user
    );
    EXECUTE format(
        'ALTER DEFAULT PRIVILEGES FOR ROLE %I IN SCHEMA public GRANT USAGE, SELECT ON SEQUENCES TO vietsales_app',
        current_user
    );
END
$$;

GRANT USAGE ON SCHEMA public TO vietsales_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO vietsales_app;
REVOKE UPDATE, DELETE, TRUNCATE ON TABLE public.audit_logs FROM vietsales_app;
GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO vietsales_app;

GRANT EXECUTE ON FUNCTION public.immutable_unaccent(TEXT) TO vietsales_app;
GRANT EXECUTE ON FUNCTION public.auth_get_login_memberships(TEXT) TO vietsales_app;
GRANT EXECUTE ON FUNCTION public.outbox_claim_pending_events(INT) TO vietsales_app;
GRANT EXECUTE ON FUNCTION public.outbox_mark_events_published(UUID[]) TO vietsales_app;
GRANT EXECUTE ON FUNCTION public.outbox_mark_events_failed(UUID[]) TO vietsales_app;

COMMIT;
