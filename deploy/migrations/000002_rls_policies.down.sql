BEGIN;

DROP FUNCTION IF EXISTS public.outbox_mark_events_failed(UUID[]);
DROP FUNCTION IF EXISTS public.outbox_mark_events_published(UUID[]);
DROP FUNCTION IF EXISTS public.outbox_claim_pending_events(INT);
DROP FUNCTION IF EXISTS public.auth_get_login_memberships(TEXT);

DROP POLICY IF EXISTS tenant_isolation ON public.audit_logs;
ALTER TABLE public.audit_logs NO FORCE ROW LEVEL SECURITY;
ALTER TABLE public.audit_logs DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON public.outbox_events;
ALTER TABLE public.outbox_events NO FORCE ROW LEVEL SECURITY;
ALTER TABLE public.outbox_events DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON public.tool_calls;
ALTER TABLE public.tool_calls NO FORCE ROW LEVEL SECURITY;
ALTER TABLE public.tool_calls DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON public.agent_runs;
ALTER TABLE public.agent_runs NO FORCE ROW LEVEL SECURITY;
ALTER TABLE public.agent_runs DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON public.knowledge_documents;
ALTER TABLE public.knowledge_documents NO FORCE ROW LEVEL SECURITY;
ALTER TABLE public.knowledge_documents DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON public.sales_activities;
ALTER TABLE public.sales_activities NO FORCE ROW LEVEL SECURITY;
ALTER TABLE public.sales_activities DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON public.leads;
ALTER TABLE public.leads NO FORCE ROW LEVEL SECURITY;
ALTER TABLE public.leads DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON public.handoff_events;
ALTER TABLE public.handoff_events NO FORCE ROW LEVEL SECURITY;
ALTER TABLE public.handoff_events DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON public.messages;
ALTER TABLE public.messages NO FORCE ROW LEVEL SECURITY;
ALTER TABLE public.messages DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON public.conversations;
ALTER TABLE public.conversations NO FORCE ROW LEVEL SECURITY;
ALTER TABLE public.conversations DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON public.customers;
ALTER TABLE public.customers NO FORCE ROW LEVEL SECURITY;
ALTER TABLE public.customers DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON public.import_jobs;
ALTER TABLE public.import_jobs NO FORCE ROW LEVEL SECURITY;
ALTER TABLE public.import_jobs DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON public.inventory;
ALTER TABLE public.inventory NO FORCE ROW LEVEL SECURITY;
ALTER TABLE public.inventory DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON public.warehouses;
ALTER TABLE public.warehouses NO FORCE ROW LEVEL SECURITY;
ALTER TABLE public.warehouses DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON public.product_prices;
ALTER TABLE public.product_prices NO FORCE ROW LEVEL SECURITY;
ALTER TABLE public.product_prices DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON public.product_images;
ALTER TABLE public.product_images NO FORCE ROW LEVEL SECURITY;
ALTER TABLE public.product_images DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON public.product_variants;
ALTER TABLE public.product_variants NO FORCE ROW LEVEL SECURITY;
ALTER TABLE public.product_variants DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON public.products;
ALTER TABLE public.products NO FORCE ROW LEVEL SECURITY;
ALTER TABLE public.products DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON public.categories;
ALTER TABLE public.categories NO FORCE ROW LEVEL SECURITY;
ALTER TABLE public.categories DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON public.tenant_settings;
ALTER TABLE public.tenant_settings NO FORCE ROW LEVEL SECURITY;
ALTER TABLE public.tenant_settings DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON public.tenant_members;
ALTER TABLE public.tenant_members NO FORCE ROW LEVEL SECURITY;
ALTER TABLE public.tenant_members DISABLE ROW LEVEL SECURITY;

COMMIT;
