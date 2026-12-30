BEGIN;

DROP TABLE IF EXISTS public.audit_logs;
DROP TABLE IF EXISTS public.outbox_events;
DROP TABLE IF EXISTS public.tool_calls;
DROP TABLE IF EXISTS public.agent_runs;
DROP TABLE IF EXISTS public.knowledge_documents;
DROP TABLE IF EXISTS public.sales_activities;
DROP TABLE IF EXISTS public.leads;
DROP TABLE IF EXISTS public.handoff_events;
DROP TABLE IF EXISTS public.messages;
DROP TABLE IF EXISTS public.conversations;
DROP TABLE IF EXISTS public.customers;
DROP TABLE IF EXISTS public.import_jobs;
DROP TABLE IF EXISTS public.inventory;
DROP TABLE IF EXISTS public.warehouses;
DROP TABLE IF EXISTS public.product_prices;
DROP TABLE IF EXISTS public.product_images;
DROP TABLE IF EXISTS public.product_variants;
DROP TABLE IF EXISTS public.products;
DROP TABLE IF EXISTS public.categories;
DROP TABLE IF EXISTS public.tenant_settings;
DROP TABLE IF EXISTS public.tenant_members;
DROP TABLE IF EXISTS public.users;
DROP TABLE IF EXISTS public.tenants;

DROP FUNCTION IF EXISTS public.immutable_unaccent(TEXT);
DROP FUNCTION IF EXISTS public.set_updated_at();

DROP EXTENSION IF EXISTS pg_trgm;
DROP EXTENSION IF EXISTS unaccent;

COMMIT;
