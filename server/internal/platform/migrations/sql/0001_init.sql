SET LOCAL check_function_bodies = false;

CREATE EXTENSION IF NOT EXISTS pgcrypto WITH SCHEMA public;

CREATE TYPE public.system_doc_category AS ENUM (
    'release_notes',
    'usage_guide',
    'install_guide',
    'faq',
    'policy',
    'other'
);

CREATE FUNCTION public.companies_default_parent() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
  IF NEW.parent_id IS NULL AND NEW.kind <> 'hq' THEN
    NEW.parent_id := '00000000-0000-4000-8000-000000000001';
  END IF;
  RETURN NEW;
END;
$$;

CREATE FUNCTION public.company_fill_from_owner() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
  uid_col text := NULLIF(TG_ARGV[0], '');
  name_col text := NULLIF(TG_ARGV[1], '');
  new_row jsonb := to_jsonb(NEW);
  old_row jsonb;
BEGIN
  IF TG_OP = 'UPDATE' THEN
    IF NEW.company_id IS DISTINCT FROM OLD.company_id THEN
      RETURN NEW;
    END IF;
    old_row := to_jsonb(OLD);
    IF (uid_col IS NULL OR new_row -> uid_col IS NOT DISTINCT FROM old_row -> uid_col)
       AND (name_col IS NULL OR new_row -> name_col IS NOT DISTINCT FROM old_row -> name_col) THEN
      RETURN NEW;
    END IF;
  ELSIF NEW.company_id IS NOT NULL THEN
    RETURN NEW;
  END IF;
  IF uid_col IS NULL AND name_col IS NULL THEN
    NEW.company_id := COALESCE(NEW.company_id, '00000000-0000-4000-8000-000000000001'::uuid);
  ELSE
    NEW.company_id := company_of_owner(
      CASE WHEN uid_col IS NULL THEN NULL ELSE (new_row ->> uid_col)::uuid END,
      CASE WHEN name_col IS NULL THEN NULL ELSE new_row ->> name_col END);
  END IF;
  RETURN NEW;
END
$$;

CREATE FUNCTION public.company_of_department(p_department_id uuid) RETURNS uuid
    LANGUAGE sql STABLE
    AS $$
  WITH RECURSIVE up AS (
    SELECT d.id, d.parent_department_id, d.company_id, 0 AS depth FROM departments d WHERE d.id = p_department_id
    UNION ALL
    SELECT p.id, p.parent_department_id, p.company_id, up.depth + 1
    FROM departments p
    JOIN up ON p.id = up.parent_department_id
    WHERE up.depth < 32
  )
  SELECT company_id FROM up WHERE parent_department_id IS NULL LIMIT 1
$$;

CREATE FUNCTION public.company_of_owner(p_user_id uuid, p_username text) RETURNS uuid
    LANGUAGE sql STABLE
    AS $$
  SELECT COALESCE(company_of_user(p_user_id), company_of_username(p_username))
$$;

CREATE FUNCTION public.company_of_user(p_user_id uuid) RETURNS uuid
    LANGUAGE sql STABLE
    AS $$
  WITH RECURSIVE up AS (
    SELECT d.id, d.parent_department_id, d.company_id, 0 AS depth
    FROM employee_profiles ep
    JOIN departments d ON d.id = ep.department_id
    WHERE ep.user_id = p_user_id
    UNION ALL
    SELECT p.id, p.parent_department_id, p.company_id, up.depth + 1
    FROM departments p
    JOIN up ON p.id = up.parent_department_id
    WHERE up.depth < 32
  )
  SELECT CASE
    WHEN p_user_id IS NULL OR NOT EXISTS (SELECT 1 FROM users WHERE id = p_user_id) THEN NULL
    ELSE COALESCE(
      (SELECT company_id FROM up WHERE parent_department_id IS NULL LIMIT 1),
      '00000000-0000-4000-8000-000000000001'::uuid)
  END
$$;

CREATE FUNCTION public.company_of_username(p_username text) RETURNS uuid
    LANGUAGE sql STABLE
    AS $$
  SELECT company_of_user(u.id)
  FROM users u
  WHERE lower(u.username) = lower(btrim(p_username)) AND btrim(COALESCE(p_username, '')) <> ''
  ORDER BY u.username
  LIMIT 1
$$;

CREATE FUNCTION public.company_setting_of(p_company_id uuid, p_key text) RETURNS text
    LANGUAGE sql STABLE
    AS $$
  WITH RECURSIVE up AS (
    SELECT c.id, c.parent_id, 0 AS depth FROM companies c WHERE c.id = p_company_id
    UNION ALL
    SELECT p.id, p.parent_id, up.depth + 1
    FROM companies p
    JOIN up ON p.id = up.parent_id
    WHERE up.depth < 32
  )
  SELECT NULLIF(btrim(s.value #>> '{}'), '')
  FROM up
  JOIN company_settings s ON s.company_id = up.id AND s.key = p_key
  WHERE NULLIF(btrim(s.value #>> '{}'), '') IS NOT NULL
  ORDER BY up.depth
  LIMIT 1
$$;

CREATE FUNCTION public.company_setting_of_user(p_user_id uuid, p_key text) RETURNS text
    LANGUAGE sql STABLE
    AS $$
  SELECT company_setting_of(company_of_user(p_user_id), p_key)
$$;

CREATE FUNCTION public.legal_entity_fill_from_company() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
  IF TG_OP = 'UPDATE' THEN
    IF NEW.legal_entity_id IS DISTINCT FROM OLD.legal_entity_id
       OR NEW.company_id IS NOT DISTINCT FROM OLD.company_id THEN
      RETURN NEW;
    END IF;
  ELSIF NEW.legal_entity_id IS NOT NULL THEN
    RETURN NEW;
  END IF;
  NEW.legal_entity_id := legal_entity_of(NEW.company_id);
  RETURN NEW;
END
$$;

CREATE FUNCTION public.legal_entity_of(p_company_id uuid) RETURNS uuid
    LANGUAGE sql STABLE
    AS $$
  WITH RECURSIVE up AS (
    SELECT c.id, c.parent_id, c.kind, 0 AS depth FROM companies c WHERE c.id = p_company_id
    UNION ALL
    SELECT p.id, p.parent_id, p.kind, up.depth + 1
    FROM companies p
    JOIN up ON p.id = up.parent_id
    WHERE up.depth < 32
  )
  SELECT id FROM up WHERE kind IN ('hq', 'subsidiary') ORDER BY depth LIMIT 1
$$;

CREATE FUNCTION public.task_company_ids(p_creator uuid, p_assignee uuid, p_metadata jsonb) RETURNS uuid[]
    LANGUAGE sql STABLE
    AS $$
  WITH names AS (
    SELECT btrim(e #>> '{}') AS username
    FROM jsonb_array_elements(
      CASE WHEN jsonb_typeof(p_metadata -> 'assignees') = 'array' THEN p_metadata -> 'assignees' ELSE '[]'::jsonb END) e
    WHERE jsonb_typeof(e) IN ('string', 'number') AND btrim(e #>> '{}') <> ''
  ), people AS (
    SELECT company_of_user(p_creator) AS company_id WHERE p_creator IS NOT NULL
    UNION ALL
    SELECT company_of_user(p_assignee) WHERE p_assignee IS NOT NULL
    UNION ALL
    SELECT company_of_username(username) FROM names
  )
  SELECT CASE
    WHEN NOT EXISTS (SELECT 1 FROM people) THEN ARRAY['00000000-0000-4000-8000-000000000001'::uuid]
    ELSE COALESCE((SELECT array_agg(DISTINCT company_id ORDER BY company_id) FROM people WHERE company_id IS NOT NULL), '{}'::uuid[])
  END
$$;

CREATE FUNCTION public.tasks_fill_company_ids() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
  IF TG_OP = 'UPDATE' THEN
    IF NEW.company_ids IS DISTINCT FROM OLD.company_ids
       OR (NEW.creator_user_id IS NOT DISTINCT FROM OLD.creator_user_id
           AND NEW.assignee_user_id IS NOT DISTINCT FROM OLD.assignee_user_id
           AND NEW.metadata -> 'assignees' IS NOT DISTINCT FROM OLD.metadata -> 'assignees') THEN
      RETURN NEW;
    END IF;
  ELSIF NEW.company_ids IS NOT NULL THEN
    RETURN NEW;
  END IF;
  NEW.company_ids := task_company_ids(NEW.creator_user_id, NEW.assignee_user_id, NEW.metadata);
  RETURN NEW;
END
$$;

CREATE TABLE public.active_login_sessions (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    username text NOT NULL,
    platform text NOT NULL,
    device_id text DEFAULT ''::text NOT NULL,
    session_id text NOT NULL,
    auth_method text DEFAULT ''::text NOT NULL,
    client_name text DEFAULT ''::text NOT NULL,
    user_agent text DEFAULT ''::text NOT NULL,
    ip text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    last_seen_at timestamp with time zone DEFAULT now() NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    revoked_at timestamp with time zone,
    CONSTRAINT active_login_sessions_platform_check CHECK ((platform = ANY (ARRAY['web'::text, 'ios'::text, 'android'::text, 'macos'::text, 'windows'::text, 'linux'::text, 'desktop'::text, 'unknown'::text]))),
    CONSTRAINT active_login_sessions_username_check CHECK ((username = lower(TRIM(BOTH FROM username))))
);

CREATE TABLE public.admin_holidays (
    holiday_date date NOT NULL,
    country text DEFAULT ''::text NOT NULL,
    name text DEFAULT ''::text NOT NULL,
    source text DEFAULT ''::text NOT NULL,
    status text DEFAULT 'approved'::text NOT NULL,
    metadata jsonb DEFAULT '{}'::jsonb NOT NULL,
    added_at timestamp with time zone,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT admin_holidays_status_check CHECK ((status = ANY (ARRAY['approved'::text, 'pending'::text, 'rejected'::text])))
);

CREATE TABLE public.agent_plan_insert_requests (
    actor_username text NOT NULL,
    idempotency_key text NOT NULL,
    request_hash text NOT NULL,
    task_legacy_id text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT agent_plan_insert_requests_actor_check CHECK ((btrim(actor_username) <> ''::text)),
    CONSTRAINT agent_plan_insert_requests_hash_check CHECK ((request_hash ~ '^[0-9a-f]{64}$'::text)),
    CONSTRAINT agent_plan_insert_requests_key_check CHECK (((char_length(idempotency_key) >= 1) AND (char_length(idempotency_key) <= 200)))
);

CREATE TABLE public.announcements (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    title text NOT NULL,
    content_md text NOT NULL,
    pinned boolean DEFAULT false NOT NULL,
    status text DEFAULT 'draft'::text NOT NULL,
    publish_at timestamp with time zone,
    expires_at timestamp with time zone,
    created_by text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    target_company_ids text[],
    company_id uuid,
    CONSTRAINT announcements_status_check CHECK ((status = ANY (ARRAY['draft'::text, 'published'::text, 'revoked'::text])))
);

CREATE TABLE public.apps (
    id text NOT NULL,
    name text NOT NULL,
    type text NOT NULL,
    base_url text NOT NULL,
    version text DEFAULT ''::text NOT NULL,
    description text DEFAULT ''::text NOT NULL,
    health_path text DEFAULT '/healthz'::text NOT NULL,
    entry_path text DEFAULT '/'::text NOT NULL,
    icon text DEFAULT ''::text NOT NULL,
    manifest jsonb DEFAULT '{}'::jsonb NOT NULL,
    status text DEFAULT 'unknown'::text NOT NULL,
    last_health_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    last_error text DEFAULT ''::text NOT NULL,
    CONSTRAINT apps_status_check CHECK ((status = ANY (ARRAY['online'::text, 'offline'::text, 'unknown'::text, 'disabled'::text])))
);

CREATE TABLE public.audit_events (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    actor_user_id uuid,
    action text NOT NULL,
    target_type text DEFAULT ''::text NOT NULL,
    target_id text DEFAULT ''::text NOT NULL,
    reason text DEFAULT ''::text NOT NULL,
    metadata jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    company_id uuid
);

CREATE TABLE public.call_participants (
    call_session_id uuid NOT NULL,
    user_id uuid NOT NULL,
    role text DEFAULT 'participant'::text NOT NULL,
    status text DEFAULT 'invited'::text NOT NULL,
    joined_at timestamp with time zone,
    left_at timestamp with time zone,
    metadata jsonb DEFAULT '{}'::jsonb NOT NULL,
    CONSTRAINT call_participants_status_check CHECK ((status = ANY (ARRAY['invited'::text, 'ringing'::text, 'requested'::text, 'joined'::text, 'declined'::text, 'missed'::text, 'left'::text])))
);

CREATE TABLE public.call_recording_sessions (
    session_id text NOT NULL,
    payload jsonb NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE public.call_sessions (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    legacy_call_id text,
    room_name text NOT NULL,
    channel_id text DEFAULT ''::text NOT NULL,
    caller_user_id uuid,
    status text DEFAULT 'ringing'::text NOT NULL,
    started_at timestamp with time zone,
    answered_at timestamp with time zone,
    ended_at timestamp with time zone,
    metadata jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    company_id uuid,
    CONSTRAINT call_sessions_status_check CHECK ((status = ANY (ARRAY['ringing'::text, 'answered'::text, 'missed'::text, 'declined'::text, 'ended'::text, 'failed'::text])))
);

CREATE TABLE public.call_summary_items (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    call_session_id uuid NOT NULL,
    summary_version integer DEFAULT 1 NOT NULL,
    section text NOT NULL,
    ordinal integer NOT NULL,
    content text NOT NULL,
    evidence_text text DEFAULT ''::text NOT NULL,
    mentioned_owner text DEFAULT ''::text NOT NULL,
    mentioned_date date,
    active boolean DEFAULT true NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT call_summary_items_content_check CHECK ((btrim(content) <> ''::text)),
    CONSTRAINT call_summary_items_ordinal_check CHECK ((ordinal >= 0)),
    CONSTRAINT call_summary_items_section_check CHECK ((section = ANY (ARRAY['topic'::text, 'decision'::text, 'done'::text, 'todo'::text, 'next_action'::text]))),
    CONSTRAINT call_summary_items_version_check CHECK ((summary_version > 0))
);

CREATE TABLE public.call_summary_runs (
    call_session_id uuid NOT NULL,
    finalize_status text DEFAULT 'queued'::text NOT NULL,
    transcript_status text DEFAULT 'queued'::text NOT NULL,
    summary_status text DEFAULT 'queued'::text NOT NULL,
    transcript_source text DEFAULT ''::text NOT NULL,
    lease_token text DEFAULT ''::text NOT NULL,
    lease_until timestamp with time zone,
    attempt_count integer DEFAULT 0 NOT NULL,
    last_error text DEFAULT ''::text NOT NULL,
    started_at timestamp with time zone,
    completed_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT call_summary_runs_attempt_check CHECK ((attempt_count >= 0)),
    CONSTRAINT call_summary_runs_finalize_status_check CHECK ((finalize_status = ANY (ARRAY['queued'::text, 'processing'::text, 'ready'::text, 'degraded'::text, 'failed'::text, 'skipped'::text]))),
    CONSTRAINT call_summary_runs_summary_status_check CHECK ((summary_status = ANY (ARRAY['queued'::text, 'processing'::text, 'ready'::text, 'degraded'::text, 'failed'::text, 'skipped'::text]))),
    CONSTRAINT call_summary_runs_transcript_status_check CHECK ((transcript_status = ANY (ARRAY['queued'::text, 'processing'::text, 'ready'::text, 'degraded'::text, 'failed'::text, 'skipped'::text])))
);

CREATE TABLE public.call_summary_task_links (
    summary_item_id uuid NOT NULL,
    task_legacy_id text NOT NULL,
    destination text NOT NULL,
    created_by_user_id uuid,
    idempotency_key text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT call_summary_task_destination_check CHECK ((destination = ANY (ARRAY['assigned'::text, 'self'::text, 'pool'::text]))),
    CONSTRAINT call_summary_task_idempotency_key_check CHECK ((btrim(idempotency_key) <> ''::text))
);

CREATE TABLE public.call_transcript_segments (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    call_session_id uuid NOT NULL,
    stream_id text NOT NULL,
    participant_username text NOT NULL,
    sequence bigint NOT NULL,
    provider_start_ms bigint DEFAULT 0 NOT NULL,
    provider_end_ms bigint DEFAULT 0 NOT NULL,
    captured_at timestamp with time zone NOT NULL,
    call_offset_ms bigint NOT NULL,
    text text NOT NULL,
    dedupe_key text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT call_transcript_segments_dedupe_check CHECK ((btrim(dedupe_key) <> ''::text)),
    CONSTRAINT call_transcript_segments_offset_check CHECK ((call_offset_ms >= 0)),
    CONSTRAINT call_transcript_segments_sequence_check CHECK ((sequence > 0)),
    CONSTRAINT call_transcript_segments_text_check CHECK ((btrim(text) <> ''::text))
);

CREATE TABLE public.call_transcript_streams (
    call_session_id uuid NOT NULL,
    stream_id text NOT NULL,
    participant_username text NOT NULL,
    anchor_at timestamp with time zone NOT NULL,
    status text DEFAULT 'queued'::text NOT NULL,
    error text DEFAULT ''::text NOT NULL,
    last_sequence bigint DEFAULT 0 NOT NULL,
    started_at timestamp with time zone DEFAULT now() NOT NULL,
    finished_at timestamp with time zone,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT call_transcript_streams_participant_check CHECK ((btrim(participant_username) <> ''::text)),
    CONSTRAINT call_transcript_streams_sequence_check CHECK ((last_sequence >= 0)),
    CONSTRAINT call_transcript_streams_status_check CHECK ((status = ANY (ARRAY['queued'::text, 'processing'::text, 'ready'::text, 'degraded'::text, 'failed'::text, 'skipped'::text]))),
    CONSTRAINT call_transcript_streams_stream_check CHECK ((btrim(stream_id) <> ''::text))
);

CREATE TABLE public.chat_channel_members (
    channel_id text NOT NULL,
    user_id uuid NOT NULL,
    role text DEFAULT 'member'::text NOT NULL,
    last_read_at timestamp with time zone,
    unread_count integer DEFAULT 0 NOT NULL,
    joined_at timestamp with time zone DEFAULT now() NOT NULL,
    left_at timestamp with time zone
);

CREATE TABLE public.chat_channels (
    id text NOT NULL,
    mattermost_channel_id text,
    type text DEFAULT 'direct'::text NOT NULL,
    display_name text DEFAULT ''::text NOT NULL,
    purpose text DEFAULT ''::text NOT NULL,
    metadata jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT chat_channels_type_check CHECK ((type = ANY (ARRAY['direct'::text, 'group'::text, 'town_square'::text, 'private'::text, 'system'::text])))
);

CREATE TABLE public.chat_messages (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    legacy_post_id text,
    channel_id text NOT NULL,
    sender_user_id uuid,
    message text DEFAULT ''::text NOT NULL,
    message_type text DEFAULT 'text'::text NOT NULL,
    root_message_id uuid,
    metadata jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    edited_at timestamp with time zone,
    deleted_at timestamp with time zone,
    CONSTRAINT chat_messages_type_check CHECK ((message_type = ANY (ARRAY['text'::text, 'markdown'::text, 'image'::text, 'video'::text, 'file'::text, 'system'::text, 'call'::text])))
);

CREATE TABLE public.chat_push_subscriptions (
    username text NOT NULL,
    enabled boolean DEFAULT false NOT NULL,
    token_hash text,
    token_hint text,
    token_issued_at timestamp with time zone,
    webhook_enabled boolean DEFAULT false NOT NULL,
    webhook_url text,
    webhook_secret_enc text,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    webhook_secret_hint text,
    webhook_secret_issued_at timestamp with time zone,
    CONSTRAINT chat_push_subscriptions_token_hash_check CHECK (((token_hash IS NULL) OR (token_hash ~ '^[a-f0-9]{64}$'::text)))
);

CREATE TABLE public.chat_push_webhook_deliveries (
    id bigint NOT NULL,
    username text NOT NULL,
    message_id text NOT NULL,
    event_id text NOT NULL,
    payload jsonb NOT NULL,
    status text DEFAULT 'pending'::text NOT NULL,
    attempts integer DEFAULT 0 NOT NULL,
    next_attempt_at timestamp with time zone DEFAULT now() NOT NULL,
    last_status_code integer,
    last_error text,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    delivered_at timestamp with time zone,
    CONSTRAINT chat_push_webhook_deliveries_attempts_check CHECK ((attempts >= 0)),
    CONSTRAINT chat_push_webhook_deliveries_status_check CHECK ((status = ANY (ARRAY['pending'::text, 'delivered'::text, 'failed'::text])))
);

CREATE SEQUENCE public.chat_push_webhook_deliveries_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE public.chat_push_webhook_deliveries_id_seq OWNED BY public.chat_push_webhook_deliveries.id;

CREATE TABLE public.chat_user_restrictions (
    username text NOT NULL,
    no_create_group boolean DEFAULT false NOT NULL,
    no_group_post boolean DEFAULT false NOT NULL,
    updated_by text DEFAULT ''::text NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    task_only boolean DEFAULT false NOT NULL
);

CREATE TABLE public.companies (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    code text NOT NULL,
    name text NOT NULL,
    kind text NOT NULL,
    active boolean DEFAULT true NOT NULL,
    sort_order integer DEFAULT 0 NOT NULL,
    mm_team_id text,
    metadata jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    parent_id uuid,
    CONSTRAINT companies_kind_check CHECK ((kind = ANY (ARRAY['hq'::text, 'branch'::text, 'subsidiary'::text]))),
    CONSTRAINT companies_parent_not_self CHECK (((parent_id IS NULL) OR (parent_id <> id))),
    CONSTRAINT companies_root_check CHECK (((parent_id IS NULL) = (kind = 'hq'::text)))
);

CREATE TABLE public.company_scope_grants (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    subject_type text NOT NULL,
    user_id uuid,
    role_id uuid,
    company_id uuid NOT NULL,
    level text NOT NULL,
    granted_by uuid,
    note text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT company_scope_grants_level_check CHECK ((level = ANY (ARRAY['view'::text, 'admin'::text]))),
    CONSTRAINT company_scope_grants_subject_check CHECK ((((subject_type = 'user'::text) = (user_id IS NOT NULL)) AND ((subject_type = 'role'::text) = (role_id IS NOT NULL)))),
    CONSTRAINT company_scope_grants_subject_type_check CHECK ((subject_type = ANY (ARRAY['user'::text, 'role'::text])))
);

CREATE TABLE public.company_settings (
    company_id uuid NOT NULL,
    key text NOT NULL,
    value jsonb NOT NULL,
    updated_by uuid,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT company_settings_key_check CHECK ((key ~ '^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$'::text))
);

CREATE TABLE public.dataset_api_tokens (
    id text NOT NULL,
    resource_id text NOT NULL,
    token_hash text NOT NULL,
    suffix text DEFAULT ''::text NOT NULL,
    mode text DEFAULT 'read'::text NOT NULL,
    label text DEFAULT ''::text NOT NULL,
    created_by text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    last_used_at timestamp with time zone,
    revoked_at timestamp with time zone
);

CREATE TABLE public.departments (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    key text NOT NULL,
    name text NOT NULL,
    parent_department_id uuid,
    lead_user_id uuid,
    sort_order integer DEFAULT 0 NOT NULL,
    active boolean DEFAULT true NOT NULL,
    metadata jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    company_id uuid DEFAULT '00000000-0000-4000-8000-000000000001'::uuid NOT NULL
);

CREATE TABLE public.devices (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    user_id uuid,
    platform text NOT NULL,
    installation_id text NOT NULL,
    app_version text DEFAULT ''::text NOT NULL,
    device_name text DEFAULT ''::text NOT NULL,
    locale text DEFAULT ''::text NOT NULL,
    timezone text DEFAULT ''::text NOT NULL,
    last_seen_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT devices_platform_check CHECK ((platform = ANY (ARRAY['ios'::text, 'android'::text, 'web'::text, 'desktop'::text])))
);

CREATE TABLE public.employee_mm_deactivation_jobs (
    user_id uuid NOT NULL,
    username text NOT NULL,
    mm_user_id text NOT NULL,
    state text DEFAULT 'pending'::text NOT NULL,
    attempts integer DEFAULT 0 NOT NULL,
    next_attempt_at timestamp with time zone DEFAULT now() NOT NULL,
    lease_until timestamp with time zone,
    last_error text DEFAULT ''::text NOT NULL,
    last_attempt_at timestamp with time zone,
    completed_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT employee_mm_deactivation_jobs_attempts_check CHECK ((attempts >= 0)),
    CONSTRAINT employee_mm_deactivation_jobs_state_check CHECK ((state = ANY (ARRAY['pending'::text, 'processing'::text, 'done'::text, 'failed'::text, 'cancelled'::text])))
);

CREATE TABLE public.employee_profiles (
    user_id uuid NOT NULL,
    department text DEFAULT ''::text NOT NULL,
    "position" text DEFAULT ''::text NOT NULL,
    reports_to_user_id uuid,
    groups text[] DEFAULT ARRAY[]::text[] NOT NULL,
    timezone text DEFAULT ''::text NOT NULL,
    active boolean DEFAULT true NOT NULL,
    mattermost_username text DEFAULT ''::text NOT NULL,
    profile jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    department_id uuid,
    position_id uuid,
    directory_visible boolean DEFAULT true NOT NULL,
    holiday_country text DEFAULT ''::text NOT NULL,
    CONSTRAINT employee_profiles_holiday_country_check CHECK ((holiday_country = ANY (ARRAY[''::text, 'CN'::text, 'JP'::text, 'TW'::text])))
);

CREATE TABLE public.feedback_reports (
    id text NOT NULL,
    reporter text NOT NULL,
    category text DEFAULT 'bug'::text NOT NULL,
    description text NOT NULL,
    attachments jsonb DEFAULT '[]'::jsonb NOT NULL,
    context jsonb DEFAULT '{}'::jsonb NOT NULL,
    status text DEFAULT 'open'::text NOT NULL,
    assignees text[] DEFAULT '{}'::text[] NOT NULL,
    reply text DEFAULT ''::text NOT NULL,
    handled_by text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    reply_translated text DEFAULT ''::text NOT NULL,
    reply_locale text DEFAULT ''::text NOT NULL,
    CONSTRAINT feedback_reports_attachments_check CHECK ((jsonb_typeof(attachments) = 'array'::text)),
    CONSTRAINT feedback_reports_category_check CHECK ((category = ANY (ARRAY['bug'::text, 'suggestion'::text, 'other'::text]))),
    CONSTRAINT feedback_reports_context_check CHECK ((jsonb_typeof(context) = 'object'::text)),
    CONSTRAINT feedback_reports_description_check CHECK (((btrim(description) <> ''::text) AND (char_length(description) <= 4000))),
    CONSTRAINT feedback_reports_id_check CHECK ((id ~ '^fb-[0-9a-z]{6,40}$'::text)),
    CONSTRAINT feedback_reports_reply_check CHECK ((char_length(reply) <= 2000)),
    CONSTRAINT feedback_reports_reply_locale_check CHECK ((reply_locale = ANY (ARRAY[''::text, 'zh-CN'::text, 'zh-TW'::text, 'ja-JP'::text, 'en-US'::text]))),
    CONSTRAINT feedback_reports_reply_translated_check CHECK ((char_length(reply_translated) <= 4000)),
    CONSTRAINT feedback_reports_reporter_check CHECK ((btrim(reporter) <> ''::text)),
    CONSTRAINT feedback_reports_status_check CHECK ((status = ANY (ARRAY['open'::text, 'in_progress'::text, 'resolved'::text, 'closed'::text])))
);

CREATE TABLE public.llm_capabilities (
    key text NOT NULL,
    name text NOT NULL,
    description text DEFAULT ''::text NOT NULL,
    sort_order integer DEFAULT 0 NOT NULL,
    reserved boolean DEFAULT false NOT NULL,
    active boolean DEFAULT true NOT NULL,
    metadata jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE public.llm_models (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    provider_id uuid NOT NULL,
    key text NOT NULL,
    name text DEFAULT ''::text NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    capabilities jsonb DEFAULT '[]'::jsonb NOT NULL,
    context_window integer DEFAULT 0 NOT NULL,
    metadata jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE public.llm_provider_secrets (
    provider_id uuid NOT NULL,
    api_key text DEFAULT ''::text NOT NULL,
    metadata jsonb DEFAULT '{}'::jsonb NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE public.llm_providers (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    key text NOT NULL,
    name text NOT NULL,
    protocol text DEFAULT 'openai_compatible'::text NOT NULL,
    base_url text DEFAULT ''::text NOT NULL,
    status text DEFAULT 'draft'::text NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    owner_username text DEFAULT ''::text NOT NULL,
    metadata jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT llm_providers_status_check CHECK ((status = ANY (ARRAY['draft'::text, 'active'::text, 'disabled'::text, 'archived'::text])))
);

CREATE TABLE public.llm_routes (
    capability_key text NOT NULL,
    display_name text DEFAULT ''::text NOT NULL,
    provider_id uuid,
    primary_model text DEFAULT ''::text NOT NULL,
    fallback_provider_id uuid,
    fallback_model text DEFAULT ''::text NOT NULL,
    enabled boolean DEFAULT false NOT NULL,
    status text DEFAULT 'draft'::text NOT NULL,
    timeout_ms integer DEFAULT 120000 NOT NULL,
    retry_count integer DEFAULT 0 NOT NULL,
    metadata jsonb DEFAULT '{}'::jsonb NOT NULL,
    updated_by text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT llm_routes_status_check CHECK ((status = ANY (ARRAY['draft'::text, 'active'::text, 'disabled'::text, 'archived'::text])))
);

CREATE TABLE public.mobile_bundle_manifests (
    channel text NOT NULL,
    latest_version text DEFAULT ''::text NOT NULL,
    bundle_url text DEFAULT ''::text NOT NULL,
    min_native_version text DEFAULT ''::text NOT NULL,
    sha256 text DEFAULT ''::text NOT NULL,
    note text DEFAULT ''::text NOT NULL,
    payload jsonb DEFAULT '{}'::jsonb NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE public.notification_push_intents (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    event_id text DEFAULT ''::text NOT NULL,
    recipient text NOT NULL,
    source text DEFAULT ''::text NOT NULL,
    kind text DEFAULT ''::text NOT NULL,
    priority text DEFAULT 'normal'::text NOT NULL,
    rank integer DEFAULT 0 NOT NULL,
    topic_key text DEFAULT ''::text NOT NULL,
    policy_action text DEFAULT 'window'::text NOT NULL,
    state text DEFAULT 'pending'::text NOT NULL,
    dedupe_key text NOT NULL,
    payload jsonb DEFAULT '{}'::jsonb NOT NULL,
    event_ids jsonb DEFAULT '[]'::jsonb NOT NULL,
    available_at timestamp with time zone DEFAULT now() NOT NULL,
    expires_at timestamp with time zone,
    claimed_at timestamp with time zone,
    released_at timestamp with time zone,
    attempts integer DEFAULT 0 NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT notification_push_intents_state_check CHECK ((state = ANY (ARRAY['pending'::text, 'processing'::text, 'released'::text, 'cancelled'::text])))
);

CREATE TABLE public.notifications (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    recipient text NOT NULL,
    kind text NOT NULL,
    title text DEFAULT ''::text NOT NULL,
    body text DEFAULT ''::text NOT NULL,
    ref_type text DEFAULT ''::text NOT NULL,
    ref_id text DEFAULT ''::text NOT NULL,
    actor text DEFAULT ''::text NOT NULL,
    payload jsonb DEFAULT '{}'::jsonb NOT NULL,
    dedupe_key text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    read_at timestamp with time zone
);

CREATE TABLE public.pending_intakes (
    key text NOT NULL,
    payload jsonb DEFAULT '{}'::jsonb NOT NULL,
    username text DEFAULT ''::text NOT NULL,
    action text DEFAULT ''::text NOT NULL,
    actor_username text DEFAULT ''::text NOT NULL,
    project_id text DEFAULT ''::text NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE public.permissions (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    key text NOT NULL,
    name text NOT NULL,
    description text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    service text DEFAULT ''::text NOT NULL
);

CREATE TABLE public.plan_pool_action_runs (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    actor_username text NOT NULL,
    idempotency_key text NOT NULL,
    action text NOT NULL,
    request_hash text NOT NULL,
    source_task_id text NOT NULL,
    target_username text NOT NULL,
    result_task_id text NOT NULL,
    removed_source_id text DEFAULT ''::text NOT NULL,
    response jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT plan_pool_action_action_check CHECK ((action = ANY (ARRAY['claim_from_pool'::text, 'dispatch_from_pool'::text]))),
    CONSTRAINT plan_pool_action_actor_check CHECK ((btrim(actor_username) <> ''::text)),
    CONSTRAINT plan_pool_action_hash_check CHECK ((request_hash ~ '^[0-9a-f]{64}$'::text)),
    CONSTRAINT plan_pool_action_key_check CHECK (((char_length(idempotency_key) >= 1) AND (char_length(idempotency_key) <= 200))),
    CONSTRAINT plan_pool_action_target_check CHECK ((btrim(target_username) <> ''::text))
);

CREATE TABLE public.plan_settle_continue_runs (
    actor text NOT NULL,
    idempotency_key text NOT NULL,
    source_task_id text NOT NULL,
    next_task_id text,
    request_digest text NOT NULL,
    expected_version timestamp with time zone NOT NULL,
    committed_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT plan_settle_continue_runs_actor_check CHECK ((btrim(actor) <> ''::text)),
    CONSTRAINT plan_settle_continue_runs_digest_check CHECK ((btrim(request_digest) <> ''::text)),
    CONSTRAINT plan_settle_continue_runs_key_check CHECK ((btrim(idempotency_key) <> ''::text))
);

CREATE TABLE public.positions (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    key text NOT NULL,
    name text NOT NULL,
    department_id uuid,
    sort_order integer DEFAULT 0 NOT NULL,
    active boolean DEFAULT true NOT NULL,
    metadata jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE public.push_history_events (
    id text NOT NULL,
    scope text DEFAULT ''::text NOT NULL,
    event text DEFAULT ''::text NOT NULL,
    status text DEFAULT ''::text NOT NULL,
    username text DEFAULT ''::text NOT NULL,
    kind text DEFAULT ''::text NOT NULL,
    provider text DEFAULT ''::text NOT NULL,
    platform text DEFAULT ''::text NOT NULL,
    recipients jsonb DEFAULT '[]'::jsonb NOT NULL,
    payload jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    source text DEFAULT ''::text NOT NULL,
    event_id text DEFAULT ''::text NOT NULL,
    topic_key text DEFAULT ''::text NOT NULL,
    policy_action text DEFAULT ''::text NOT NULL,
    batch_id text DEFAULT ''::text NOT NULL,
    priority text DEFAULT ''::text NOT NULL,
    scheduled_at timestamp with time zone,
    released_at timestamp with time zone
);

CREATE TABLE public.push_tokens (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    device_id uuid NOT NULL,
    provider text NOT NULL,
    token text NOT NULL,
    environment text DEFAULT 'production'::text NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    last_registered_at timestamp with time zone DEFAULT now() NOT NULL,
    invalidated_at timestamp with time zone,
    metadata jsonb DEFAULT '{}'::jsonb NOT NULL,
    CONSTRAINT push_tokens_provider_check CHECK ((provider = ANY (ARRAY['apns'::text, 'apns-voip'::text, 'fcm'::text, 'webpush'::text])))
);

CREATE TABLE public.recurring_task_templates (
    id text NOT NULL,
    title text DEFAULT ''::text NOT NULL,
    description text DEFAULT ''::text NOT NULL,
    priority text DEFAULT ''::text NOT NULL,
    assignees jsonb DEFAULT '[]'::jsonb NOT NULL,
    creator_username text DEFAULT ''::text NOT NULL,
    recurrence text DEFAULT ''::text NOT NULL,
    active boolean DEFAULT true NOT NULL,
    last_run text DEFAULT ''::text NOT NULL,
    payload jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    company_id uuid
);

CREATE TABLE public.reminders (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    task_id uuid,
    user_id uuid,
    title text NOT NULL,
    body text DEFAULT ''::text NOT NULL,
    status text DEFAULT 'scheduled'::text NOT NULL,
    scheduled_at timestamp with time zone NOT NULL,
    fired_at timestamp with time zone,
    metadata jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    company_id uuid,
    CONSTRAINT reminders_status_check CHECK ((status = ANY (ARRAY['scheduled'::text, 'sent'::text, 'cancelled'::text, 'failed'::text, 'done'::text])))
);

CREATE TABLE public.resource_folders (
    id text NOT NULL,
    name text NOT NULL,
    owner text DEFAULT ''::text NOT NULL,
    parent_id text,
    visibility text DEFAULT 'private'::text NOT NULL,
    acl jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    company_id uuid,
    CONSTRAINT resource_folders_visibility_check CHECK ((visibility = ANY (ARRAY['inherit'::text, 'private'::text, 'team'::text, 'company'::text, 'public'::text])))
);

CREATE TABLE public.resource_table_rows (
    id text NOT NULL,
    resource_id text NOT NULL,
    data jsonb DEFAULT '{}'::jsonb NOT NULL,
    source text DEFAULT 'manual'::text NOT NULL,
    external_id text,
    created_by text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    deleted_at timestamp with time zone
);

CREATE TABLE public.resources (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    legacy_id text,
    category text DEFAULT 'note'::text NOT NULL,
    title text NOT NULL,
    body text DEFAULT ''::text NOT NULL,
    owner_user_id uuid,
    visibility text DEFAULT 'private'::text NOT NULL,
    acl jsonb DEFAULT '{}'::jsonb NOT NULL,
    metadata jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    deleted_at timestamp with time zone,
    type text DEFAULT 'article'::text NOT NULL,
    effective_at timestamp with time zone,
    expires_at timestamp with time zone,
    payload jsonb DEFAULT '{}'::jsonb NOT NULL,
    company_id uuid,
    CONSTRAINT resources_effective_expires_check CHECK (((expires_at IS NULL) OR (effective_at IS NULL) OR (expires_at > effective_at))),
    CONSTRAINT resources_payload_object_check CHECK ((jsonb_typeof(payload) = 'object'::text)),
    CONSTRAINT resources_type_check CHECK ((type = ANY (ARRAY['table'::text, 'article'::text, 'file'::text, 'credential'::text]))),
    CONSTRAINT resources_visibility_check CHECK ((visibility = ANY (ARRAY['inherit'::text, 'private'::text, 'team'::text, 'company'::text, 'public'::text])))
);

CREATE TABLE public.role_permissions (
    role_id uuid NOT NULL,
    permission_id uuid NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE public.roles (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    key text NOT NULL,
    name text NOT NULL,
    description text DEFAULT ''::text NOT NULL,
    scope text DEFAULT 'global'::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE public.service_tokens (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    service_id text NOT NULL,
    token_hash text NOT NULL,
    scopes text[] DEFAULT ARRAY[]::text[] NOT NULL,
    expires_at timestamp with time zone,
    revoked_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE public.settings (
    key text NOT NULL,
    value jsonb NOT NULL,
    updated_by uuid,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE public.system_docs (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    slug text NOT NULL,
    title text NOT NULL,
    body text NOT NULL,
    tags text[] DEFAULT ARRAY[]::text[] NOT NULL,
    version integer DEFAULT 1 NOT NULL,
    status text DEFAULT 'published'::text NOT NULL,
    updated_by uuid,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    metadata jsonb DEFAULT '{}'::jsonb NOT NULL,
    category public.system_doc_category DEFAULT 'other'::public.system_doc_category NOT NULL,
    summary text DEFAULT ''::text NOT NULL,
    release_date date,
    version_label text DEFAULT ''::text NOT NULL,
    created_by_username text DEFAULT ''::text NOT NULL,
    updated_by_username text DEFAULT ''::text NOT NULL,
    CONSTRAINT system_docs_status_check CHECK ((status = ANY (ARRAY['draft'::text, 'published'::text, 'archived'::text])))
);

CREATE TABLE public.task_comments (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    task_id uuid NOT NULL,
    author_user_id uuid,
    body text NOT NULL,
    source_post_id text DEFAULT ''::text NOT NULL,
    metadata jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    legacy_id text,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE public.task_effect_jobs (
    id text NOT NULL,
    task_id text NOT NULL,
    event_type text NOT NULL,
    payload jsonb DEFAULT '{}'::jsonb NOT NULL,
    state text DEFAULT 'pending'::text NOT NULL,
    attempts integer DEFAULT 0 NOT NULL,
    next_attempt_at timestamp with time zone DEFAULT now() NOT NULL,
    lease_until timestamp with time zone,
    last_error text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT task_effect_jobs_state_check CHECK ((state = ANY (ARRAY['pending'::text, 'processing'::text, 'done'::text, 'failed'::text])))
);

CREATE TABLE public.task_voice_reminders (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    task_id uuid NOT NULL,
    target_user_id uuid NOT NULL,
    trigger_type text NOT NULL,
    schedule_key text NOT NULL,
    scheduled_at timestamp with time zone NOT NULL,
    status text DEFAULT 'queued'::text NOT NULL,
    attempt integer DEFAULT 1 NOT NULL,
    call_session_id text DEFAULT ''::text NOT NULL,
    outcome text DEFAULT ''::text NOT NULL,
    summary text DEFAULT ''::text NOT NULL,
    last_error text DEFAULT ''::text NOT NULL,
    dedupe_key text NOT NULL,
    acknowledged_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT task_voice_reminders_attempt_check CHECK (((attempt >= 1) AND (attempt <= 2))),
    CONSTRAINT task_voice_reminders_status_check CHECK ((status = ANY (ARRAY['queued'::text, 'claimed'::text, 'ringing'::text, 'answered'::text, 'acknowledged'::text, 'no_answer'::text, 'failed'::text, 'unreachable'::text, 'exhausted'::text, 'cancelled'::text]))),
    CONSTRAINT task_voice_reminders_trigger_check CHECK ((trigger_type = ANY (ARRAY['boss_assigned'::text, 'due_soon'::text])))
);

CREATE TABLE public.tasks (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    legacy_id text,
    title text NOT NULL,
    description text DEFAULT ''::text NOT NULL,
    status text DEFAULT 'open'::text NOT NULL,
    priority text DEFAULT 'normal'::text NOT NULL,
    creator_user_id uuid,
    assignee_user_id uuid,
    source_channel_id text DEFAULT ''::text NOT NULL,
    source_post_id text DEFAULT ''::text NOT NULL,
    due_at timestamp with time zone,
    completed_at timestamp with time zone,
    metadata jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    company_ids uuid[] NOT NULL,
    CONSTRAINT tasks_priority_check CHECK ((priority = ANY (ARRAY['low'::text, 'normal'::text, 'high'::text, 'urgent'::text]))),
    CONSTRAINT tasks_status_check CHECK ((status = ANY (ARRAY['open'::text, 'accepted'::text, 'declined'::text, 'in_progress'::text, 'done'::text, 'cancelled'::text])))
);

CREATE TABLE public.user_permission_overrides (
    user_id uuid NOT NULL,
    permission_id uuid NOT NULL,
    effect text NOT NULL,
    updated_by uuid,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT user_permission_overrides_effect_check CHECK ((effect = ANY (ARRAY['grant'::text, 'deny'::text])))
);

CREATE TABLE public.user_roles (
    user_id uuid NOT NULL,
    role_id uuid NOT NULL,
    granted_by uuid,
    granted_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE public.users (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    username text NOT NULL,
    email text,
    display_name text DEFAULT ''::text NOT NULL,
    avatar_url text DEFAULT ''::text NOT NULL,
    status text DEFAULT 'active'::text NOT NULL,
    source text DEFAULT 'jclaw'::text NOT NULL,
    mattermost_user_id text,
    metadata jsonb DEFAULT '{}'::jsonb NOT NULL,
    last_login_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    principal_type text DEFAULT 'placeholder'::text NOT NULL,
    CONSTRAINT users_principal_type_check CHECK ((principal_type = ANY (ARRAY['employee'::text, 'service'::text, 'test'::text, 'placeholder'::text]))),
    CONSTRAINT users_status_check CHECK ((status = ANY (ARRAY['active'::text, 'invited'::text, 'disabled'::text, 'deleted'::text])))
);

CREATE TABLE public.workbench_daily_export_revisions (
    export_id text NOT NULL,
    task_id text NOT NULL,
    employee_id text NOT NULL,
    username text DEFAULT ''::text NOT NULL,
    work_date date NOT NULL,
    revision bigint NOT NULL,
    content_hash text NOT NULL,
    payload jsonb NOT NULL,
    first_exported_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    company_id uuid,
    CONSTRAINT workbench_daily_export_revisions_revision_check CHECK ((revision >= 1))
);

CREATE TABLE public.workbench_directory_snapshots (
    name text NOT NULL,
    payload jsonb NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE public.worker_notification_attributes (
    notification_id uuid NOT NULL,
    attr_key text NOT NULL,
    attr_value text DEFAULT ''::text NOT NULL
);

CREATE TABLE public.worker_notification_targets (
    notification_id uuid NOT NULL,
    ordinal integer NOT NULL,
    target text NOT NULL
);

CREATE TABLE public.worker_notifications (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    task_id text DEFAULT ''::text NOT NULL,
    kind text DEFAULT ''::text NOT NULL,
    target text DEFAULT ''::text NOT NULL,
    source text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    legacy_key text DEFAULT ''::text NOT NULL
);

CREATE TABLE public.worker_task_action_receipts (
    actor_username text NOT NULL,
    idempotency_key text NOT NULL,
    action text NOT NULL,
    task_id text NOT NULL,
    request_hash text NOT NULL,
    response jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT worker_task_action_receipts_action_check CHECK ((action = ANY (ARRAY['edit'::text, 'comment'::text, 'delete'::text]))),
    CONSTRAINT worker_task_action_receipts_request_hash_check CHECK ((request_hash ~ '^[a-f0-9]{64}$'::text))
);

ALTER TABLE ONLY public.chat_push_webhook_deliveries ALTER COLUMN id SET DEFAULT nextval('public.chat_push_webhook_deliveries_id_seq'::regclass);

ALTER TABLE ONLY public.active_login_sessions
    ADD CONSTRAINT active_login_sessions_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.admin_holidays
    ADD CONSTRAINT admin_holidays_pkey PRIMARY KEY (holiday_date, country);

ALTER TABLE ONLY public.agent_plan_insert_requests
    ADD CONSTRAINT agent_plan_insert_requests_pk PRIMARY KEY (actor_username, idempotency_key);

ALTER TABLE ONLY public.announcements
    ADD CONSTRAINT announcements_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.apps
    ADD CONSTRAINT apps_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.audit_events
    ADD CONSTRAINT audit_events_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.call_participants
    ADD CONSTRAINT call_participants_pkey PRIMARY KEY (call_session_id, user_id);

ALTER TABLE ONLY public.call_recording_sessions
    ADD CONSTRAINT call_recording_sessions_pkey PRIMARY KEY (session_id);

ALTER TABLE ONLY public.call_sessions
    ADD CONSTRAINT call_sessions_legacy_call_id_key UNIQUE (legacy_call_id);

ALTER TABLE ONLY public.call_sessions
    ADD CONSTRAINT call_sessions_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.call_summary_items
    ADD CONSTRAINT call_summary_items_call_session_id_summary_version_section__key UNIQUE (call_session_id, summary_version, section, ordinal);

ALTER TABLE ONLY public.call_summary_items
    ADD CONSTRAINT call_summary_items_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.call_summary_runs
    ADD CONSTRAINT call_summary_runs_pkey PRIMARY KEY (call_session_id);

ALTER TABLE ONLY public.call_summary_task_links
    ADD CONSTRAINT call_summary_task_links_pkey PRIMARY KEY (summary_item_id);

ALTER TABLE ONLY public.call_transcript_segments
    ADD CONSTRAINT call_transcript_segments_call_session_id_dedupe_key_key UNIQUE (call_session_id, dedupe_key);

ALTER TABLE ONLY public.call_transcript_segments
    ADD CONSTRAINT call_transcript_segments_call_session_id_stream_id_sequence_key UNIQUE (call_session_id, stream_id, sequence);

ALTER TABLE ONLY public.call_transcript_segments
    ADD CONSTRAINT call_transcript_segments_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.call_transcript_streams
    ADD CONSTRAINT call_transcript_streams_pkey PRIMARY KEY (call_session_id, stream_id);

ALTER TABLE ONLY public.chat_channel_members
    ADD CONSTRAINT chat_channel_members_pkey PRIMARY KEY (channel_id, user_id);

ALTER TABLE ONLY public.chat_channels
    ADD CONSTRAINT chat_channels_mattermost_channel_id_key UNIQUE (mattermost_channel_id);

ALTER TABLE ONLY public.chat_channels
    ADD CONSTRAINT chat_channels_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.chat_messages
    ADD CONSTRAINT chat_messages_legacy_post_id_key UNIQUE (legacy_post_id);

ALTER TABLE ONLY public.chat_messages
    ADD CONSTRAINT chat_messages_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.chat_push_subscriptions
    ADD CONSTRAINT chat_push_subscriptions_pkey PRIMARY KEY (username);

ALTER TABLE ONLY public.chat_push_webhook_deliveries
    ADD CONSTRAINT chat_push_webhook_deliveries_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.chat_push_webhook_deliveries
    ADD CONSTRAINT chat_push_webhook_deliveries_username_message_key UNIQUE (username, message_id);

ALTER TABLE ONLY public.chat_user_restrictions
    ADD CONSTRAINT chat_user_restrictions_pkey PRIMARY KEY (username);

ALTER TABLE ONLY public.companies
    ADD CONSTRAINT companies_code_key UNIQUE (code);

ALTER TABLE ONLY public.companies
    ADD CONSTRAINT companies_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.company_scope_grants
    ADD CONSTRAINT company_scope_grants_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.company_settings
    ADD CONSTRAINT company_settings_pkey PRIMARY KEY (company_id, key);

ALTER TABLE ONLY public.dataset_api_tokens
    ADD CONSTRAINT dataset_api_tokens_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.dataset_api_tokens
    ADD CONSTRAINT dataset_api_tokens_token_hash_key UNIQUE (token_hash);

ALTER TABLE ONLY public.departments
    ADD CONSTRAINT departments_key_key UNIQUE (key);

ALTER TABLE ONLY public.departments
    ADD CONSTRAINT departments_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.devices
    ADD CONSTRAINT devices_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.devices
    ADD CONSTRAINT devices_platform_installation_id_key UNIQUE (platform, installation_id);

ALTER TABLE ONLY public.employee_mm_deactivation_jobs
    ADD CONSTRAINT employee_mm_deactivation_jobs_pkey PRIMARY KEY (user_id);

ALTER TABLE ONLY public.employee_profiles
    ADD CONSTRAINT employee_profiles_pkey PRIMARY KEY (user_id);

ALTER TABLE ONLY public.feedback_reports
    ADD CONSTRAINT feedback_reports_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.llm_capabilities
    ADD CONSTRAINT llm_capabilities_pkey PRIMARY KEY (key);

ALTER TABLE ONLY public.llm_models
    ADD CONSTRAINT llm_models_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.llm_models
    ADD CONSTRAINT llm_models_provider_key_unique UNIQUE (provider_id, key);

ALTER TABLE ONLY public.llm_provider_secrets
    ADD CONSTRAINT llm_provider_secrets_pkey PRIMARY KEY (provider_id);

ALTER TABLE ONLY public.llm_providers
    ADD CONSTRAINT llm_providers_key_key UNIQUE (key);

ALTER TABLE ONLY public.llm_providers
    ADD CONSTRAINT llm_providers_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.llm_routes
    ADD CONSTRAINT llm_routes_pkey PRIMARY KEY (capability_key);

ALTER TABLE ONLY public.mobile_bundle_manifests
    ADD CONSTRAINT mobile_bundle_manifests_pkey PRIMARY KEY (channel);

ALTER TABLE ONLY public.notification_push_intents
    ADD CONSTRAINT notification_push_intents_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.notifications
    ADD CONSTRAINT notifications_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.pending_intakes
    ADD CONSTRAINT pending_intakes_pkey PRIMARY KEY (key);

ALTER TABLE ONLY public.permissions
    ADD CONSTRAINT permissions_key_key UNIQUE (key);

ALTER TABLE ONLY public.permissions
    ADD CONSTRAINT permissions_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.plan_pool_action_runs
    ADD CONSTRAINT plan_pool_action_actor_key_unique UNIQUE (actor_username, idempotency_key);

ALTER TABLE ONLY public.plan_pool_action_runs
    ADD CONSTRAINT plan_pool_action_runs_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.plan_pool_action_runs
    ADD CONSTRAINT plan_pool_action_source_unique UNIQUE (source_task_id);

ALTER TABLE ONLY public.plan_settle_continue_runs
    ADD CONSTRAINT plan_settle_continue_runs_pkey PRIMARY KEY (actor, idempotency_key);

ALTER TABLE ONLY public.positions
    ADD CONSTRAINT positions_key_key UNIQUE (key);

ALTER TABLE ONLY public.positions
    ADD CONSTRAINT positions_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.push_history_events
    ADD CONSTRAINT push_history_events_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.push_tokens
    ADD CONSTRAINT push_tokens_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.push_tokens
    ADD CONSTRAINT push_tokens_provider_token_key UNIQUE (provider, token);

ALTER TABLE ONLY public.recurring_task_templates
    ADD CONSTRAINT recurring_task_templates_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.reminders
    ADD CONSTRAINT reminders_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.resource_folders
    ADD CONSTRAINT resource_folders_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.resource_table_rows
    ADD CONSTRAINT resource_table_rows_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.resources
    ADD CONSTRAINT resources_legacy_id_key UNIQUE (legacy_id);

ALTER TABLE ONLY public.resources
    ADD CONSTRAINT resources_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.role_permissions
    ADD CONSTRAINT role_permissions_pkey PRIMARY KEY (role_id, permission_id);

ALTER TABLE ONLY public.roles
    ADD CONSTRAINT roles_key_key UNIQUE (key);

ALTER TABLE ONLY public.roles
    ADD CONSTRAINT roles_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.service_tokens
    ADD CONSTRAINT service_tokens_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.service_tokens
    ADD CONSTRAINT service_tokens_token_hash_key UNIQUE (token_hash);

ALTER TABLE ONLY public.settings
    ADD CONSTRAINT settings_pkey PRIMARY KEY (key);

ALTER TABLE ONLY public.system_docs
    ADD CONSTRAINT system_docs_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.system_docs
    ADD CONSTRAINT system_docs_slug_key UNIQUE (slug);

ALTER TABLE ONLY public.task_comments
    ADD CONSTRAINT task_comments_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.task_effect_jobs
    ADD CONSTRAINT task_effect_jobs_identity_unique UNIQUE (task_id, event_type);

ALTER TABLE ONLY public.task_effect_jobs
    ADD CONSTRAINT task_effect_jobs_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.task_voice_reminders
    ADD CONSTRAINT task_voice_reminders_dedupe_key_key UNIQUE (dedupe_key);

ALTER TABLE ONLY public.task_voice_reminders
    ADD CONSTRAINT task_voice_reminders_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.tasks
    ADD CONSTRAINT tasks_legacy_id_key UNIQUE (legacy_id);

ALTER TABLE ONLY public.tasks
    ADD CONSTRAINT tasks_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.user_permission_overrides
    ADD CONSTRAINT user_permission_overrides_pkey PRIMARY KEY (user_id, permission_id);

ALTER TABLE ONLY public.user_roles
    ADD CONSTRAINT user_roles_one_role_per_user UNIQUE (user_id);

ALTER TABLE ONLY public.user_roles
    ADD CONSTRAINT user_roles_pkey PRIMARY KEY (user_id, role_id);

ALTER TABLE ONLY public.users
    ADD CONSTRAINT users_email_key UNIQUE (email);

ALTER TABLE ONLY public.users
    ADD CONSTRAINT users_mattermost_user_id_key UNIQUE (mattermost_user_id);

ALTER TABLE ONLY public.users
    ADD CONSTRAINT users_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.users
    ADD CONSTRAINT users_username_key UNIQUE (username);

ALTER TABLE ONLY public.workbench_daily_export_revisions
    ADD CONSTRAINT workbench_daily_export_revisions_pkey PRIMARY KEY (export_id);

ALTER TABLE ONLY public.workbench_directory_snapshots
    ADD CONSTRAINT workbench_directory_snapshots_pkey PRIMARY KEY (name);

ALTER TABLE ONLY public.worker_notification_attributes
    ADD CONSTRAINT worker_notification_attributes_pkey PRIMARY KEY (notification_id, attr_key);

ALTER TABLE ONLY public.worker_notification_targets
    ADD CONSTRAINT worker_notification_targets_pkey PRIMARY KEY (notification_id, ordinal);

ALTER TABLE ONLY public.worker_notifications
    ADD CONSTRAINT worker_notifications_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.worker_task_action_receipts
    ADD CONSTRAINT worker_task_action_receipts_pkey PRIMARY KEY (actor_username, idempotency_key);

CREATE INDEX announcements_company_idx ON public.announcements USING btree (company_id);

CREATE INDEX announcements_status_pinned_publish_idx ON public.announcements USING btree (status, pinned DESC, publish_at DESC);

CREATE INDEX audit_events_company_idx ON public.audit_events USING btree (company_id);

CREATE INDEX call_sessions_company_idx ON public.call_sessions USING btree (company_id);

CREATE UNIQUE INDEX chat_push_subscriptions_token_hash_key ON public.chat_push_subscriptions USING btree (token_hash) WHERE (token_hash IS NOT NULL);

CREATE INDEX chat_push_webhook_deliveries_created_idx ON public.chat_push_webhook_deliveries USING btree (created_at);

CREATE INDEX chat_push_webhook_deliveries_due_idx ON public.chat_push_webhook_deliveries USING btree (status, next_attempt_at);

CREATE INDEX companies_parent_idx ON public.companies USING btree (parent_id);

CREATE UNIQUE INDEX companies_single_hq_idx ON public.companies USING btree (kind) WHERE (kind = 'hq'::text);

CREATE INDEX company_scope_grants_company_idx ON public.company_scope_grants USING btree (company_id);

CREATE UNIQUE INDEX company_scope_grants_role_uniq ON public.company_scope_grants USING btree (role_id, company_id) WHERE (subject_type = 'role'::text);

CREATE UNIQUE INDEX company_scope_grants_user_uniq ON public.company_scope_grants USING btree (user_id, company_id) WHERE (subject_type = 'user'::text);

CREATE INDEX departments_company_id_idx ON public.departments USING btree (company_id);

CREATE INDEX feedback_reports_reporter_idx ON public.feedback_reports USING btree (reporter, created_at DESC);

CREATE INDEX idx_active_login_sessions_expires_at ON public.active_login_sessions USING btree (expires_at);

CREATE UNIQUE INDEX idx_active_login_sessions_user_platform_device ON public.active_login_sessions USING btree (username, platform, device_id);

CREATE INDEX idx_active_login_sessions_username ON public.active_login_sessions USING btree (username);

CREATE INDEX idx_admin_holidays_status_date ON public.admin_holidays USING btree (status, holiday_date);

CREATE UNIQUE INDEX idx_agent_plan_insert_requests_task ON public.agent_plan_insert_requests USING btree (task_legacy_id);

CREATE INDEX idx_apps_status ON public.apps USING btree (status);

CREATE INDEX idx_audit_events_action_created ON public.audit_events USING btree (action, created_at DESC);

CREATE UNIQUE INDEX idx_audit_events_mcp_idempotency ON public.audit_events USING btree (action, ((metadata ->> 'idempotency_key'::text))) WHERE ((action = 'boss.mcp.tool_call'::text) AND (metadata ? 'idempotency_key'::text) AND ((metadata ->> 'idempotency_key'::text) <> ''::text));

CREATE INDEX idx_call_participants_user ON public.call_participants USING btree (user_id, status);

CREATE INDEX idx_call_recording_sessions_assistant_action ON public.call_recording_sessions USING btree (session_id) WHERE (btrim(COALESCE((payload ->> 'assistantActionId'::text), ''::text), (((((' '::text || chr(9)) || chr(10)) || chr(11)) || chr(12)) || chr(13))) <> ''::text);

CREATE INDEX idx_call_recording_sessions_call_session_ref ON public.call_recording_sessions USING btree (lower(btrim(COALESCE((payload ->> 'callSessionId'::text), ''::text), (((((' '::text || chr(9)) || chr(10)) || chr(11)) || chr(12)) || chr(13)))));

CREATE INDEX idx_call_recording_sessions_room_name ON public.call_recording_sessions USING btree (((payload ->> 'roomName'::text)));

CREATE INDEX idx_call_recording_sessions_status_recording ON public.call_recording_sessions USING btree (session_id) WHERE (lower(btrim(COALESCE((payload ->> 'status'::text), ''::text), (((((' '::text || chr(9)) || chr(10)) || chr(11)) || chr(12)) || chr(13)))) = 'recording'::text);

CREATE INDEX idx_call_sessions_status ON public.call_sessions USING btree (status, created_at DESC);

CREATE INDEX idx_call_summary_items_session_active ON public.call_summary_items USING btree (call_session_id, active, summary_version, section, ordinal);

CREATE INDEX idx_call_summary_runs_lease ON public.call_summary_runs USING btree (finalize_status, lease_until);

CREATE UNIQUE INDEX idx_call_summary_task_links_actor_idempotency ON public.call_summary_task_links USING btree (COALESCE(created_by_user_id, '00000000-0000-0000-0000-000000000000'::uuid), idempotency_key);

CREATE INDEX idx_call_summary_task_links_task ON public.call_summary_task_links USING btree (task_legacy_id);

CREATE INDEX idx_call_transcript_segments_timeline ON public.call_transcript_segments USING btree (call_session_id, call_offset_ms, captured_at, stream_id, sequence);

CREATE INDEX idx_call_transcript_streams_participant ON public.call_transcript_streams USING btree (call_session_id, participant_username, started_at);

CREATE INDEX idx_chat_members_user ON public.chat_channel_members USING btree (user_id, unread_count DESC);

CREATE INDEX idx_chat_messages_channel_created ON public.chat_messages USING btree (channel_id, created_at DESC);

CREATE INDEX idx_dataset_api_tokens_resource ON public.dataset_api_tokens USING btree (resource_id);

CREATE INDEX idx_departments_active_name ON public.departments USING btree (active, name);

CREATE INDEX idx_departments_parent_order ON public.departments USING btree (parent_department_id, sort_order, name);

CREATE INDEX idx_devices_user ON public.devices USING btree (user_id, platform);

CREATE INDEX idx_employee_profiles_department ON public.employee_profiles USING btree (department, active);

CREATE INDEX idx_employee_profiles_department_id ON public.employee_profiles USING btree (department_id, active);

CREATE INDEX idx_employee_profiles_directory ON public.employee_profiles USING btree (directory_visible, active, user_id);

CREATE INDEX idx_employee_profiles_position_id ON public.employee_profiles USING btree (position_id);

CREATE INDEX idx_employee_profiles_reports_to_user_id ON public.employee_profiles USING btree (reports_to_user_id);

CREATE INDEX idx_llm_capabilities_sort ON public.llm_capabilities USING btree (sort_order, key);

CREATE INDEX idx_llm_models_provider_enabled ON public.llm_models USING btree (provider_id, enabled, key);

CREATE INDEX idx_llm_providers_status ON public.llm_providers USING btree (status, enabled, updated_at DESC);

CREATE INDEX idx_llm_routes_fallback_provider ON public.llm_routes USING btree (fallback_provider_id);

CREATE INDEX idx_llm_routes_provider ON public.llm_routes USING btree (provider_id, enabled, updated_at DESC);

CREATE UNIQUE INDEX idx_notification_push_intents_dedupe ON public.notification_push_intents USING btree (recipient, dedupe_key);

CREATE INDEX idx_notification_push_intents_due ON public.notification_push_intents USING btree (available_at, created_at) WHERE (state = 'pending'::text);

CREATE INDEX idx_notification_push_intents_topic ON public.notification_push_intents USING btree (recipient, topic_key, created_at DESC) WHERE ((state = 'pending'::text) AND (topic_key <> ''::text));

CREATE UNIQUE INDEX idx_notifications_dedupe ON public.notifications USING btree (dedupe_key) WHERE (dedupe_key <> ''::text);

CREATE INDEX idx_notifications_lower_recipient_created ON public.notifications USING btree (lower(recipient), created_at DESC, id DESC);

CREATE INDEX idx_notifications_lower_recipient_unread ON public.notifications USING btree (lower(recipient), kind) WHERE (read_at IS NULL);

CREATE INDEX idx_notifications_recipient_created ON public.notifications USING btree (recipient, created_at DESC);

CREATE INDEX idx_notifications_recipient_unread ON public.notifications USING btree (recipient, read_at);

CREATE INDEX idx_pending_intakes_action_updated ON public.pending_intakes USING btree (action, updated_at DESC);

CREATE INDEX idx_pending_intakes_username ON public.pending_intakes USING btree (username);

CREATE INDEX idx_plan_pool_action_result ON public.plan_pool_action_runs USING btree (result_task_id);

CREATE INDEX idx_positions_department_order ON public.positions USING btree (department_id, sort_order, name);

CREATE INDEX idx_push_history_kind_created ON public.push_history_events USING btree (kind, created_at DESC);

CREATE INDEX idx_push_history_policy_created ON public.push_history_events USING btree (policy_action, created_at DESC);

CREATE INDEX idx_push_history_scope_created ON public.push_history_events USING btree (scope, created_at DESC);

CREATE INDEX idx_push_history_status_created ON public.push_history_events USING btree (status, created_at DESC);

CREATE INDEX idx_push_history_username_created ON public.push_history_events USING btree (username, created_at DESC);

CREATE INDEX idx_push_tokens_device ON public.push_tokens USING btree (device_id, enabled);

CREATE INDEX idx_recurring_task_templates_active ON public.recurring_task_templates USING btree (active, recurrence, last_run);

CREATE INDEX idx_recurring_task_templates_creator ON public.recurring_task_templates USING btree (creator_username, active);

CREATE INDEX idx_reminders_due ON public.reminders USING btree (status, scheduled_at);

CREATE INDEX idx_resource_folders_parent ON public.resource_folders USING btree (parent_id);

CREATE INDEX idx_resource_table_rows_data ON public.resource_table_rows USING gin (data jsonb_path_ops);

CREATE UNIQUE INDEX idx_resource_table_rows_external ON public.resource_table_rows USING btree (resource_id, external_id) WHERE (external_id IS NOT NULL);

CREATE INDEX idx_resource_table_rows_resource_id ON public.resource_table_rows USING btree (resource_id, id);

CREATE INDEX idx_resource_table_rows_updated ON public.resource_table_rows USING btree (resource_id, updated_at DESC);

CREATE INDEX idx_resources_acl_gin ON public.resources USING gin (acl);

CREATE INDEX idx_resources_effective_expires ON public.resources USING btree (effective_at, expires_at) WHERE (deleted_at IS NULL);

CREATE INDEX idx_resources_folder_id ON public.resources USING btree (((metadata ->> 'folder_id'::text))) WHERE (deleted_at IS NULL);

CREATE INDEX idx_resources_owner_category ON public.resources USING btree (owner_user_id, category, updated_at DESC);

CREATE INDEX idx_resources_payload_gin ON public.resources USING gin (payload);

CREATE INDEX idx_resources_type_updated ON public.resources USING btree (type, updated_at DESC) WHERE (deleted_at IS NULL);

CREATE INDEX idx_system_docs_category_status_updated ON public.system_docs USING btree (category, status, updated_at DESC);

CREATE INDEX idx_system_docs_tags ON public.system_docs USING gin (tags);

CREATE UNIQUE INDEX idx_task_comments_legacy_id ON public.task_comments USING btree (legacy_id) WHERE ((legacy_id IS NOT NULL) AND (legacy_id <> ''::text));

CREATE INDEX idx_task_comments_task_created ON public.task_comments USING btree (task_id, created_at);

CREATE INDEX idx_task_effect_jobs_due ON public.task_effect_jobs USING btree (state, next_attempt_at, created_at) WHERE (state = ANY (ARRAY['pending'::text, 'processing'::text]));

CREATE INDEX idx_task_voice_reminders_due ON public.task_voice_reminders USING btree (status, scheduled_at);

CREATE INDEX idx_task_voice_reminders_task ON public.task_voice_reminders USING btree (task_id, created_at DESC);

CREATE INDEX idx_tasks_assignee_status ON public.tasks USING btree (assignee_user_id, status, due_at);

CREATE INDEX idx_tasks_assignee_updated ON public.tasks USING btree (assignee_user_id, updated_at DESC);

CREATE INDEX idx_tasks_creator_updated ON public.tasks USING btree (creator_user_id, updated_at DESC);

CREATE INDEX idx_tasks_metadata_assignees ON public.tasks USING gin (((metadata -> 'assignees'::text)));

CREATE INDEX idx_tasks_plan_date ON public.tasks USING btree (btrim((metadata ->> 'plan_date'::text))) WHERE (COALESCE((metadata ->> 'plan_kind'::text), ''::text) <> ''::text);

CREATE INDEX idx_tasks_plan_week_of ON public.tasks USING btree (btrim((metadata ->> 'week_of'::text))) WHERE (COALESCE((metadata ->> 'plan_kind'::text), ''::text) <> ''::text);

CREATE INDEX idx_tasks_rescheduled_from ON public.tasks USING btree (((metadata ->> 'rescheduled_from'::text))) WHERE (metadata ? 'rescheduled_from'::text);

CREATE INDEX idx_tasks_updated_page ON public.tasks USING btree (updated_at DESC, COALESCE(legacy_id, (id)::text) DESC);

CREATE INDEX idx_user_permission_overrides_permission ON public.user_permission_overrides USING btree (permission_id);

CREATE INDEX idx_users_email_lower ON public.users USING btree (lower(email));

CREATE INDEX idx_users_principal_type_status ON public.users USING btree (principal_type, status);

CREATE INDEX idx_users_username_lower ON public.users USING btree (lower(username));

CREATE INDEX idx_workbench_daily_export_revisions_task ON public.workbench_daily_export_revisions USING btree (task_id);

CREATE INDEX idx_worker_notifications_created ON public.worker_notifications USING btree (created_at DESC);

CREATE UNIQUE INDEX idx_worker_notifications_legacy_key ON public.worker_notifications USING btree (legacy_key) WHERE (legacy_key <> ''::text);

CREATE INDEX idx_worker_notifications_task_kind ON public.worker_notifications USING btree (task_id, kind, created_at DESC);

CREATE INDEX plan_settle_continue_runs_source_idx ON public.plan_settle_continue_runs USING btree (source_task_id, created_at DESC);

CREATE INDEX recurring_task_templates_company_idx ON public.recurring_task_templates USING btree (company_id);

CREATE INDEX reminders_company_idx ON public.reminders USING btree (company_id);

CREATE INDEX resource_folders_company_idx ON public.resource_folders USING btree (company_id);

CREATE INDEX resources_company_idx ON public.resources USING btree (company_id);

CREATE INDEX tasks_company_ids_idx ON public.tasks USING gin (company_ids);

CREATE INDEX workbench_daily_export_revisions_company_idx ON public.workbench_daily_export_revisions USING btree (company_id);

CREATE INDEX workbench_daily_export_revisions_work_date_idx ON public.workbench_daily_export_revisions USING btree (work_date);

CREATE STATISTICS public.call_recording_sessions_assistant_action_stats ON btrim(COALESCE(payload ->> 'assistantActionId'::text, ''::text), ((((' '::text || chr(9)) || chr(10)) || chr(11)) || chr(12)) || chr(13)) FROM public.call_recording_sessions;

CREATE TRIGGER announcements_company_trg BEFORE INSERT OR UPDATE ON public.announcements FOR EACH ROW EXECUTE FUNCTION public.company_fill_from_owner('', 'created_by');

CREATE TRIGGER audit_events_company_trg BEFORE INSERT OR UPDATE ON public.audit_events FOR EACH ROW EXECUTE FUNCTION public.company_fill_from_owner('actor_user_id', '');

CREATE TRIGGER call_sessions_company_trg BEFORE INSERT OR UPDATE ON public.call_sessions FOR EACH ROW EXECUTE FUNCTION public.company_fill_from_owner('caller_user_id', '');

CREATE TRIGGER companies_default_parent_trg BEFORE INSERT ON public.companies FOR EACH ROW EXECUTE FUNCTION public.companies_default_parent();

CREATE TRIGGER recurring_task_templates_company_trg BEFORE INSERT OR UPDATE ON public.recurring_task_templates FOR EACH ROW EXECUTE FUNCTION public.company_fill_from_owner('', 'creator_username');

CREATE TRIGGER reminders_company_trg BEFORE INSERT OR UPDATE ON public.reminders FOR EACH ROW EXECUTE FUNCTION public.company_fill_from_owner('user_id', '');

CREATE TRIGGER resource_folders_company_trg BEFORE INSERT OR UPDATE ON public.resource_folders FOR EACH ROW EXECUTE FUNCTION public.company_fill_from_owner('', 'owner');

CREATE TRIGGER resources_company_trg BEFORE INSERT OR UPDATE ON public.resources FOR EACH ROW EXECUTE FUNCTION public.company_fill_from_owner('owner_user_id', '');

CREATE TRIGGER tasks_company_ids_trg BEFORE INSERT OR UPDATE ON public.tasks FOR EACH ROW EXECUTE FUNCTION public.tasks_fill_company_ids();

CREATE TRIGGER workbench_daily_export_revisions_company_trg BEFORE INSERT OR UPDATE ON public.workbench_daily_export_revisions FOR EACH ROW EXECUTE FUNCTION public.company_fill_from_owner('', 'username');

ALTER TABLE ONLY public.agent_plan_insert_requests
    ADD CONSTRAINT agent_plan_insert_requests_task_fk FOREIGN KEY (task_legacy_id) REFERENCES public.tasks(legacy_id) ON DELETE RESTRICT DEFERRABLE INITIALLY DEFERRED;

ALTER TABLE ONLY public.announcements
    ADD CONSTRAINT announcements_company_id_fkey FOREIGN KEY (company_id) REFERENCES public.companies(id) ON DELETE RESTRICT;

ALTER TABLE ONLY public.audit_events
    ADD CONSTRAINT audit_events_actor_user_id_fkey FOREIGN KEY (actor_user_id) REFERENCES public.users(id) ON DELETE SET NULL;

ALTER TABLE ONLY public.audit_events
    ADD CONSTRAINT audit_events_company_id_fkey FOREIGN KEY (company_id) REFERENCES public.companies(id) ON DELETE RESTRICT;

ALTER TABLE ONLY public.call_participants
    ADD CONSTRAINT call_participants_call_session_id_fkey FOREIGN KEY (call_session_id) REFERENCES public.call_sessions(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.call_participants
    ADD CONSTRAINT call_participants_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.call_sessions
    ADD CONSTRAINT call_sessions_caller_user_id_fkey FOREIGN KEY (caller_user_id) REFERENCES public.users(id) ON DELETE SET NULL;

ALTER TABLE ONLY public.call_sessions
    ADD CONSTRAINT call_sessions_company_id_fkey FOREIGN KEY (company_id) REFERENCES public.companies(id) ON DELETE RESTRICT;

ALTER TABLE ONLY public.call_summary_items
    ADD CONSTRAINT call_summary_items_call_session_id_fkey FOREIGN KEY (call_session_id) REFERENCES public.call_sessions(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.call_summary_runs
    ADD CONSTRAINT call_summary_runs_call_session_id_fkey FOREIGN KEY (call_session_id) REFERENCES public.call_sessions(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.call_summary_task_links
    ADD CONSTRAINT call_summary_task_links_created_by_user_id_fkey FOREIGN KEY (created_by_user_id) REFERENCES public.users(id) ON DELETE SET NULL;

ALTER TABLE ONLY public.call_summary_task_links
    ADD CONSTRAINT call_summary_task_links_summary_item_id_fkey FOREIGN KEY (summary_item_id) REFERENCES public.call_summary_items(id) ON DELETE RESTRICT;

ALTER TABLE ONLY public.call_summary_task_links
    ADD CONSTRAINT call_summary_task_links_task_legacy_id_fkey FOREIGN KEY (task_legacy_id) REFERENCES public.tasks(legacy_id) ON DELETE RESTRICT;

ALTER TABLE ONLY public.call_transcript_segments
    ADD CONSTRAINT call_transcript_segments_call_session_id_fkey FOREIGN KEY (call_session_id) REFERENCES public.call_sessions(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.call_transcript_segments
    ADD CONSTRAINT call_transcript_segments_stream_fk FOREIGN KEY (call_session_id, stream_id) REFERENCES public.call_transcript_streams(call_session_id, stream_id) ON DELETE CASCADE;

ALTER TABLE ONLY public.call_transcript_streams
    ADD CONSTRAINT call_transcript_streams_call_session_id_fkey FOREIGN KEY (call_session_id) REFERENCES public.call_sessions(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.chat_channel_members
    ADD CONSTRAINT chat_channel_members_channel_id_fkey FOREIGN KEY (channel_id) REFERENCES public.chat_channels(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.chat_channel_members
    ADD CONSTRAINT chat_channel_members_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.chat_messages
    ADD CONSTRAINT chat_messages_channel_id_fkey FOREIGN KEY (channel_id) REFERENCES public.chat_channels(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.chat_messages
    ADD CONSTRAINT chat_messages_root_message_id_fkey FOREIGN KEY (root_message_id) REFERENCES public.chat_messages(id) ON DELETE SET NULL;

ALTER TABLE ONLY public.chat_messages
    ADD CONSTRAINT chat_messages_sender_user_id_fkey FOREIGN KEY (sender_user_id) REFERENCES public.users(id) ON DELETE SET NULL;

ALTER TABLE ONLY public.companies
    ADD CONSTRAINT companies_parent_id_fkey FOREIGN KEY (parent_id) REFERENCES public.companies(id) ON DELETE RESTRICT;

ALTER TABLE ONLY public.company_scope_grants
    ADD CONSTRAINT company_scope_grants_company_id_fkey FOREIGN KEY (company_id) REFERENCES public.companies(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.company_scope_grants
    ADD CONSTRAINT company_scope_grants_granted_by_fkey FOREIGN KEY (granted_by) REFERENCES public.users(id) ON DELETE SET NULL;

ALTER TABLE ONLY public.company_scope_grants
    ADD CONSTRAINT company_scope_grants_role_id_fkey FOREIGN KEY (role_id) REFERENCES public.roles(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.company_scope_grants
    ADD CONSTRAINT company_scope_grants_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.company_settings
    ADD CONSTRAINT company_settings_company_id_fkey FOREIGN KEY (company_id) REFERENCES public.companies(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.company_settings
    ADD CONSTRAINT company_settings_updated_by_fkey FOREIGN KEY (updated_by) REFERENCES public.users(id) ON DELETE SET NULL;

ALTER TABLE ONLY public.departments
    ADD CONSTRAINT departments_company_id_fkey FOREIGN KEY (company_id) REFERENCES public.companies(id) ON DELETE RESTRICT;

ALTER TABLE ONLY public.departments
    ADD CONSTRAINT departments_lead_user_id_fkey FOREIGN KEY (lead_user_id) REFERENCES public.users(id) ON DELETE SET NULL;

ALTER TABLE ONLY public.departments
    ADD CONSTRAINT departments_parent_department_id_fkey FOREIGN KEY (parent_department_id) REFERENCES public.departments(id) ON DELETE SET NULL;

ALTER TABLE ONLY public.devices
    ADD CONSTRAINT devices_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.employee_mm_deactivation_jobs
    ADD CONSTRAINT employee_mm_deactivation_jobs_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.employee_profiles
    ADD CONSTRAINT employee_profiles_department_id_fkey FOREIGN KEY (department_id) REFERENCES public.departments(id) ON DELETE SET NULL;

ALTER TABLE ONLY public.employee_profiles
    ADD CONSTRAINT employee_profiles_position_id_fkey FOREIGN KEY (position_id) REFERENCES public.positions(id) ON DELETE SET NULL;

ALTER TABLE ONLY public.employee_profiles
    ADD CONSTRAINT employee_profiles_reports_to_user_id_fkey FOREIGN KEY (reports_to_user_id) REFERENCES public.users(id) ON DELETE SET NULL;

ALTER TABLE ONLY public.employee_profiles
    ADD CONSTRAINT employee_profiles_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.llm_models
    ADD CONSTRAINT llm_models_provider_id_fkey FOREIGN KEY (provider_id) REFERENCES public.llm_providers(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.llm_provider_secrets
    ADD CONSTRAINT llm_provider_secrets_provider_id_fkey FOREIGN KEY (provider_id) REFERENCES public.llm_providers(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.llm_routes
    ADD CONSTRAINT llm_routes_capability_key_fkey FOREIGN KEY (capability_key) REFERENCES public.llm_capabilities(key) ON DELETE CASCADE;

ALTER TABLE ONLY public.llm_routes
    ADD CONSTRAINT llm_routes_fallback_provider_id_fkey FOREIGN KEY (fallback_provider_id) REFERENCES public.llm_providers(id) ON DELETE SET NULL;

ALTER TABLE ONLY public.llm_routes
    ADD CONSTRAINT llm_routes_provider_id_fkey FOREIGN KEY (provider_id) REFERENCES public.llm_providers(id) ON DELETE SET NULL;

ALTER TABLE ONLY public.plan_pool_action_runs
    ADD CONSTRAINT plan_pool_action_runs_result_task_id_fkey FOREIGN KEY (result_task_id) REFERENCES public.tasks(legacy_id) ON DELETE RESTRICT;

ALTER TABLE ONLY public.plan_pool_action_runs
    ADD CONSTRAINT plan_pool_action_runs_source_task_id_fkey FOREIGN KEY (source_task_id) REFERENCES public.tasks(legacy_id) ON DELETE RESTRICT;

ALTER TABLE ONLY public.plan_settle_continue_runs
    ADD CONSTRAINT plan_settle_continue_runs_next_task_id_fkey FOREIGN KEY (next_task_id) REFERENCES public.tasks(legacy_id) ON DELETE RESTRICT;

ALTER TABLE ONLY public.plan_settle_continue_runs
    ADD CONSTRAINT plan_settle_continue_runs_source_task_id_fkey FOREIGN KEY (source_task_id) REFERENCES public.tasks(legacy_id) ON DELETE RESTRICT;

ALTER TABLE ONLY public.positions
    ADD CONSTRAINT positions_department_id_fkey FOREIGN KEY (department_id) REFERENCES public.departments(id) ON DELETE SET NULL;

ALTER TABLE ONLY public.push_tokens
    ADD CONSTRAINT push_tokens_device_id_fkey FOREIGN KEY (device_id) REFERENCES public.devices(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.recurring_task_templates
    ADD CONSTRAINT recurring_task_templates_company_id_fkey FOREIGN KEY (company_id) REFERENCES public.companies(id) ON DELETE RESTRICT;

ALTER TABLE ONLY public.reminders
    ADD CONSTRAINT reminders_company_id_fkey FOREIGN KEY (company_id) REFERENCES public.companies(id) ON DELETE RESTRICT;

ALTER TABLE ONLY public.reminders
    ADD CONSTRAINT reminders_task_id_fkey FOREIGN KEY (task_id) REFERENCES public.tasks(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.reminders
    ADD CONSTRAINT reminders_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.resource_folders
    ADD CONSTRAINT resource_folders_company_id_fkey FOREIGN KEY (company_id) REFERENCES public.companies(id) ON DELETE RESTRICT;

ALTER TABLE ONLY public.resources
    ADD CONSTRAINT resources_company_id_fkey FOREIGN KEY (company_id) REFERENCES public.companies(id) ON DELETE RESTRICT;

ALTER TABLE ONLY public.resources
    ADD CONSTRAINT resources_owner_user_id_fkey FOREIGN KEY (owner_user_id) REFERENCES public.users(id) ON DELETE SET NULL;

ALTER TABLE ONLY public.role_permissions
    ADD CONSTRAINT role_permissions_permission_id_fkey FOREIGN KEY (permission_id) REFERENCES public.permissions(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.role_permissions
    ADD CONSTRAINT role_permissions_role_id_fkey FOREIGN KEY (role_id) REFERENCES public.roles(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.settings
    ADD CONSTRAINT settings_updated_by_fkey FOREIGN KEY (updated_by) REFERENCES public.users(id) ON DELETE SET NULL;

ALTER TABLE ONLY public.system_docs
    ADD CONSTRAINT system_docs_updated_by_fkey FOREIGN KEY (updated_by) REFERENCES public.users(id) ON DELETE SET NULL;

ALTER TABLE ONLY public.task_comments
    ADD CONSTRAINT task_comments_author_user_id_fkey FOREIGN KEY (author_user_id) REFERENCES public.users(id) ON DELETE SET NULL;

ALTER TABLE ONLY public.task_comments
    ADD CONSTRAINT task_comments_task_id_fkey FOREIGN KEY (task_id) REFERENCES public.tasks(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.task_effect_jobs
    ADD CONSTRAINT task_effect_jobs_task_id_fkey FOREIGN KEY (task_id) REFERENCES public.tasks(legacy_id) ON DELETE CASCADE;

ALTER TABLE ONLY public.task_voice_reminders
    ADD CONSTRAINT task_voice_reminders_target_user_id_fkey FOREIGN KEY (target_user_id) REFERENCES public.users(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.task_voice_reminders
    ADD CONSTRAINT task_voice_reminders_task_id_fkey FOREIGN KEY (task_id) REFERENCES public.tasks(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.tasks
    ADD CONSTRAINT tasks_assignee_user_id_fkey FOREIGN KEY (assignee_user_id) REFERENCES public.users(id) ON DELETE SET NULL;

ALTER TABLE ONLY public.tasks
    ADD CONSTRAINT tasks_creator_user_id_fkey FOREIGN KEY (creator_user_id) REFERENCES public.users(id) ON DELETE SET NULL;

ALTER TABLE ONLY public.user_permission_overrides
    ADD CONSTRAINT user_permission_overrides_permission_id_fkey FOREIGN KEY (permission_id) REFERENCES public.permissions(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.user_permission_overrides
    ADD CONSTRAINT user_permission_overrides_updated_by_fkey FOREIGN KEY (updated_by) REFERENCES public.users(id) ON DELETE SET NULL;

ALTER TABLE ONLY public.user_permission_overrides
    ADD CONSTRAINT user_permission_overrides_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.user_roles
    ADD CONSTRAINT user_roles_granted_by_fkey FOREIGN KEY (granted_by) REFERENCES public.users(id) ON DELETE SET NULL;

ALTER TABLE ONLY public.user_roles
    ADD CONSTRAINT user_roles_role_id_fkey FOREIGN KEY (role_id) REFERENCES public.roles(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.user_roles
    ADD CONSTRAINT user_roles_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.workbench_daily_export_revisions
    ADD CONSTRAINT workbench_daily_export_revisions_company_id_fkey FOREIGN KEY (company_id) REFERENCES public.companies(id) ON DELETE RESTRICT;

ALTER TABLE ONLY public.worker_notification_attributes
    ADD CONSTRAINT worker_notification_attributes_notification_id_fkey FOREIGN KEY (notification_id) REFERENCES public.worker_notifications(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.worker_notification_targets
    ADD CONSTRAINT worker_notification_targets_notification_id_fkey FOREIGN KEY (notification_id) REFERENCES public.worker_notifications(id) ON DELETE CASCADE;

INSERT INTO public.companies (id, code, name, kind, active, sort_order, mm_team_id, metadata, created_at, updated_at, parent_id) VALUES ('00000000-0000-4000-8000-000000000001', 'hq', '本部', 'hq', true, 0, NULL, '{}', '2026-12-09 06:49:58.625538+00', '2026-12-09 06:49:58.625538+00', NULL);

INSERT INTO public.roles (id, key, name, description, scope, created_at, updated_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', 'super_admin', '超级管理员', 'JClaw 最高管理员，拥有所有权限', 'global', '2026-12-09 06:49:57.811029+00', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.roles (id, key, name, description, scope, created_at, updated_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', 'boss', '老板/经营层', '全公司业务视角和核心管理权限', 'global', '2026-12-09 06:49:57.811029+00', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.roles (id, key, name, description, scope, created_at, updated_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', 'ceo', 'CEO（兼容）', '兼容旧 role=ceo，权限等同 boss', 'global', '2026-12-09 06:49:57.811029+00', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.roles (id, key, name, description, scope, created_at, updated_at) VALUES ('17ddb4e0-af33-455e-a782-5e202cacaed9', 'manager', '主管', '团队范围管理权限', 'global', '2026-12-09 06:49:57.811029+00', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.roles (id, key, name, description, scope, created_at, updated_at) VALUES ('e30cf843-ef62-4caa-b3bd-b525791c617b', 'member', '普通员工', '普通员工基础权限', 'global', '2026-12-09 06:49:57.811029+00', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.roles (id, key, name, description, scope, created_at, updated_at) VALUES ('b432d40f-e0eb-427c-9c1b-5f0eb66571ef', 'bot', '系统机器人', '系统机器人或自动化账号', 'global', '2026-12-09 06:49:57.811029+00', '2026-12-09 06:49:57.811029+00');

INSERT INTO public.company_scope_grants (id, subject_type, user_id, role_id, company_id, level, granted_by, note, created_at) VALUES ('dc6c15d4-f257-4c6a-9c8f-6ab8d9b5421a', 'role', NULL, '3787a885-0f1b-4d14-9905-d926bdc57b6c', '00000000-0000-4000-8000-000000000001', 'admin', NULL, 'migrated from org.company.view_all (0287)', '2026-12-09 06:49:58.647344+00');
INSERT INTO public.company_scope_grants (id, subject_type, user_id, role_id, company_id, level, granted_by, note, created_at) VALUES ('d4d785e3-d6e5-4a0d-a658-94b854d8859c', 'role', NULL, '34d130db-3d43-44c0-9594-96826b6938bd', '00000000-0000-4000-8000-000000000001', 'admin', NULL, 'migrated from org.company.view_all (0287)', '2026-12-09 06:49:58.647344+00');

INSERT INTO public.llm_capabilities (key, name, description, sort_order, reserved, active, metadata, created_at, updated_at) VALUES ('main', '主 LLM', '默认主路由，其他能力未单独指定时继承它。', 10, false, true, '{}', '2026-12-09 06:49:57.923782+00', '2026-12-09 06:49:57.923782+00');
INSERT INTO public.llm_capabilities (key, name, description, sort_order, reserved, active, metadata, created_at, updated_at) VALUES ('chat', '聊天 LLM', '@jclaw 文本聊天、意图分类、闲聊回复。', 20, false, true, '{}', '2026-12-09 06:49:57.923782+00', '2026-12-09 06:49:57.923782+00');
INSERT INTO public.llm_capabilities (key, name, description, sort_order, reserved, active, metadata, created_at, updated_at) VALUES ('decompose', '任务拆解 LLM', '任务拆解和步骤规划。', 30, false, true, '{}', '2026-12-09 06:49:57.923782+00', '2026-12-09 06:49:57.923782+00');
INSERT INTO public.llm_capabilities (key, name, description, sort_order, reserved, active, metadata, created_at, updated_at) VALUES ('asr', '语音转写引擎', '通话录音、聊天语音转文字的识别引擎。', 40, false, true, '{}', '2026-12-09 06:49:57.923782+00', '2026-12-09 06:49:57.923782+00');
INSERT INTO public.llm_capabilities (key, name, description, sort_order, reserved, active, metadata, created_at, updated_at) VALUES ('transcribe', '会议纪要 LLM', '把转写文本整理成纪要、待办、决定。', 50, false, true, '{}', '2026-12-09 06:49:57.923782+00', '2026-12-09 06:49:57.923782+00');
INSERT INTO public.llm_capabilities (key, name, description, sort_order, reserved, active, metadata, created_at, updated_at) VALUES ('realtime', '实时语音', 'AI 接线员实时听说链路。', 60, false, true, '{}', '2026-12-09 06:49:57.923782+00', '2026-12-09 06:49:57.923782+00');
INSERT INTO public.llm_capabilities (key, name, description, sort_order, reserved, active, metadata, created_at, updated_at) VALUES ('vision', '视觉 LLM', '图片、截图、白板等多模态识别。', 70, false, true, '{}', '2026-12-09 06:49:57.923782+00', '2026-12-09 06:49:57.923782+00');
INSERT INTO public.llm_capabilities (key, name, description, sort_order, reserved, active, metadata, created_at, updated_at) VALUES ('embedding', '向量 LLM', '语义检索、向量召回，当前预留。', 80, true, true, '{}', '2026-12-09 06:49:57.923782+00', '2026-12-09 06:49:57.923782+00');
INSERT INTO public.llm_capabilities (key, name, description, sort_order, reserved, active, metadata, created_at, updated_at) VALUES ('voice_chat', '语音助手大脑', '用户主动呼叫 AI 助手时使用的文本大脑与对话推理模型。', 25, false, true, '{}', '2026-12-09 06:49:57.938171+00', '2026-12-09 06:49:57.938171+00');
INSERT INTO public.llm_capabilities (key, name, description, sort_order, reserved, active, metadata, created_at, updated_at) VALUES ('voice_tts', '语音播报', '电话提醒、语音助手播报所使用的语音合成模型与参数。', 65, false, true, '{}', '2026-12-09 06:49:57.938171+00', '2026-12-09 06:49:57.938171+00');

INSERT INTO public.llm_routes (capability_key, display_name, provider_id, primary_model, fallback_provider_id, fallback_model, enabled, status, timeout_ms, retry_count, metadata, updated_by, created_at, updated_at) VALUES ('main', '主 LLM', NULL, '', NULL, '', false, 'draft', 120000, 0, '{}', '', '2026-12-09 06:49:57.923782+00', '2026-12-09 06:49:57.923782+00');
INSERT INTO public.llm_routes (capability_key, display_name, provider_id, primary_model, fallback_provider_id, fallback_model, enabled, status, timeout_ms, retry_count, metadata, updated_by, created_at, updated_at) VALUES ('chat', '聊天 LLM', NULL, '', NULL, '', false, 'draft', 120000, 0, '{}', '', '2026-12-09 06:49:57.923782+00', '2026-12-09 06:49:57.923782+00');
INSERT INTO public.llm_routes (capability_key, display_name, provider_id, primary_model, fallback_provider_id, fallback_model, enabled, status, timeout_ms, retry_count, metadata, updated_by, created_at, updated_at) VALUES ('decompose', '任务拆解 LLM', NULL, '', NULL, '', false, 'draft', 120000, 0, '{}', '', '2026-12-09 06:49:57.923782+00', '2026-12-09 06:49:57.923782+00');
INSERT INTO public.llm_routes (capability_key, display_name, provider_id, primary_model, fallback_provider_id, fallback_model, enabled, status, timeout_ms, retry_count, metadata, updated_by, created_at, updated_at) VALUES ('asr', '语音转写引擎', NULL, '', NULL, '', false, 'draft', 120000, 0, '{}', '', '2026-12-09 06:49:57.923782+00', '2026-12-09 06:49:57.923782+00');
INSERT INTO public.llm_routes (capability_key, display_name, provider_id, primary_model, fallback_provider_id, fallback_model, enabled, status, timeout_ms, retry_count, metadata, updated_by, created_at, updated_at) VALUES ('transcribe', '会议纪要 LLM', NULL, '', NULL, '', false, 'draft', 120000, 0, '{}', '', '2026-12-09 06:49:57.923782+00', '2026-12-09 06:49:57.923782+00');
INSERT INTO public.llm_routes (capability_key, display_name, provider_id, primary_model, fallback_provider_id, fallback_model, enabled, status, timeout_ms, retry_count, metadata, updated_by, created_at, updated_at) VALUES ('realtime', '实时语音', NULL, '', NULL, '', false, 'draft', 120000, 0, '{}', '', '2026-12-09 06:49:57.923782+00', '2026-12-09 06:49:57.923782+00');
INSERT INTO public.llm_routes (capability_key, display_name, provider_id, primary_model, fallback_provider_id, fallback_model, enabled, status, timeout_ms, retry_count, metadata, updated_by, created_at, updated_at) VALUES ('vision', '视觉 LLM', NULL, '', NULL, '', false, 'draft', 120000, 0, '{}', '', '2026-12-09 06:49:57.923782+00', '2026-12-09 06:49:57.923782+00');
INSERT INTO public.llm_routes (capability_key, display_name, provider_id, primary_model, fallback_provider_id, fallback_model, enabled, status, timeout_ms, retry_count, metadata, updated_by, created_at, updated_at) VALUES ('embedding', '向量 LLM', NULL, '', NULL, '', false, 'draft', 120000, 0, '{}', '', '2026-12-09 06:49:57.923782+00', '2026-12-09 06:49:57.923782+00');
INSERT INTO public.llm_routes (capability_key, display_name, provider_id, primary_model, fallback_provider_id, fallback_model, enabled, status, timeout_ms, retry_count, metadata, updated_by, created_at, updated_at) VALUES ('voice_chat', '语音助手大脑', NULL, '', NULL, '', false, 'draft', 120000, 0, '{}', '', '2026-12-09 06:49:57.938171+00', '2026-12-09 06:49:57.938171+00');
INSERT INTO public.llm_routes (capability_key, display_name, provider_id, primary_model, fallback_provider_id, fallback_model, enabled, status, timeout_ms, retry_count, metadata, updated_by, created_at, updated_at) VALUES ('voice_tts', '语音播报', NULL, '', NULL, '', false, 'draft', 120000, 0, '{}', '', '2026-12-09 06:49:57.938171+00', '2026-12-09 06:49:57.938171+00');

INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('028e259b-d7b5-4090-98e8-54e25dd4631a', 'auth.login', '登录', '兼容旧 manifest 登录权限', '2026-12-09 06:49:57.811029+00', 'auth');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('7523abf5-015b-4e93-9e14-9d1459b73a00', 'auth.session', '会话', '兼容旧 manifest 会话权限', '2026-12-09 06:49:57.811029+00', 'auth');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('1872d00a-6f80-46af-a44f-7aa0f80de351', 'auth.session.read', '读取会话', '查看自己的登录态和身份摘要', '2026-12-09 06:49:57.811029+00', 'auth');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('5531f7fe-e234-43ed-8b67-bc1c8e34dcea', 'auth.user.read', '查看用户', '查看 JClaw 用户账号', '2026-12-09 06:49:57.811029+00', 'auth');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('aee06f75-6e18-4830-a53b-b3a0cca182e3', 'auth.user.write', '管理用户', '启用、禁用或维护 JClaw 用户账号', '2026-12-09 06:49:57.811029+00', 'auth');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('a0108293-f44b-4632-bf96-83d441191f1d', 'auth.role.read', '查看角色', '查看角色和权限配置', '2026-12-09 06:49:57.811029+00', 'auth');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('590e3737-dbeb-41de-acb1-697dd3d1fbfe', 'auth.role.write', '管理角色', '新增、修改、删除角色', '2026-12-09 06:49:57.811029+00', 'auth');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('25b0ab7b-6c6a-4fef-807a-31632f354f62', 'auth.permission.read', '查看权限', '查看当前账号权限摘要', '2026-12-09 06:49:57.811029+00', 'auth');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('672cc3eb-a3e7-445d-8f7c-b0a88dff8236', 'auth.permission.assign', '分配权限', '给角色分配权限或给用户分配角色', '2026-12-09 06:49:57.811029+00', 'auth');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('b0958b00-0bba-4922-ba15-9ec6009dc50c', 'authz.read', '查看权限', '兼容旧权限查询 key', '2026-12-09 06:49:57.811029+00', 'auth');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('e00750cf-cf4d-4637-8a9e-a307644d82ab', 'authz.write', '管理权限', '兼容旧权限管理 key', '2026-12-09 06:49:57.811029+00', 'auth');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('0a61c539-8472-4176-baae-60357984dd58', 'people.read', '查看员工', '兼容旧员工读取 key', '2026-12-09 06:49:57.811029+00', 'people');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('f507df61-67f0-4524-8e67-d1bcf35a2b66', 'people.write', '编辑员工', '兼容旧员工编辑 key', '2026-12-09 06:49:57.811029+00', 'people');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('ec98f71d-a484-4e2c-9d02-e64c95a5c137', 'people.employee.read', '查看员工', '查看员工档案和通讯录', '2026-12-09 06:49:57.811029+00', 'people');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('2bf5edd0-e6dc-4b2a-a3d3-8dc6b70cd3f8', 'people.employee.write', '编辑员工', '创建、更新、停用员工档案', '2026-12-09 06:49:57.811029+00', 'people');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('438ac5b8-0dc5-404e-b5a2-cf323e1f99cc', 'people.department.read', '查看组织', '查看部门和汇报关系', '2026-12-09 06:49:57.811029+00', 'people');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('4388b461-d2d8-4503-a5f1-64fca4b45b5c', 'people.department.write', '维护组织', '维护部门和汇报关系', '2026-12-09 06:49:57.811029+00', 'people');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('9256ab05-aad9-40da-b835-6e1f421ce91b', 'people.avatar.read', '查看头像', '查看员工头像', '2026-12-09 06:49:57.811029+00', 'people');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('9ced7239-94d4-431f-b752-60a2068d2cfa', 'people.avatar.write', '管理头像', '上传或调整员工头像', '2026-12-09 06:49:57.811029+00', 'people');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('0dec9744-d974-40c1-a074-21d7c23633d9', 'worker.tasks', '任务', '兼容旧任务菜单 key', '2026-12-09 06:49:57.811029+00', 'worker');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('8cc833b0-7dbf-4ecf-88d6-adf8930771a7', 'worker.reminders', '提醒', '兼容旧提醒菜单 key', '2026-12-09 06:49:57.811029+00', 'worker');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('e10b47be-52b3-4f97-ad59-b8ec56db7b65', 'worker.push', '推送配置', '兼容旧推送配置 key', '2026-12-09 06:49:57.811029+00', 'worker');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('72f96385-2204-4c9b-9192-88311ab01a46', 'worker.task.read', '查看任务', '查看自己可见范围内的任务', '2026-12-09 06:49:57.811029+00', 'worker');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('cdc46862-4fbd-4219-8025-c1b91189847d', 'worker.task.create', '创建任务', '创建任务或触发任务拆解', '2026-12-09 06:49:57.811029+00', 'worker');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('2735cfac-d1ed-4b83-833b-ce14f4c3ea60', 'worker.task.assign_self', '分派给自己', '只能把任务分派给自己', '2026-12-09 06:49:57.811029+00', 'worker');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('d6118c5a-9992-4df9-a632-fe43c695417e', 'worker.task.assign_team', '分派给团队', '把任务分派给直属团队成员', '2026-12-09 06:49:57.811029+00', 'worker');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('e8744eec-8916-4c95-9aeb-67f9bfa9100f', 'worker.task.assign_all', '分派给全员', '把任务分派给任意员工', '2026-12-09 06:49:57.811029+00', 'worker');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('0752b00d-ac0b-4043-ba0c-3bcdda16c527', 'worker.task.manage_own', '管理自己任务', '处理自己相关任务', '2026-12-09 06:49:57.811029+00', 'worker');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('9975ce36-7759-4a45-b31b-e4bf5c559294', 'worker.task.manage_team', '管理团队任务', '处理团队范围内任务', '2026-12-09 06:49:57.811029+00', 'worker');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('ad7bc70c-c96b-44cd-8eb2-297ff07dfec5', 'worker.task.manage_all', '管理全部任务', '处理全部任务', '2026-12-09 06:49:57.811029+00', 'worker');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('bf4ae5d8-512f-4c90-b3ab-3ce93e5300e8', 'worker.reminder.read', '查看提醒', '查看提醒', '2026-12-09 06:49:57.811029+00', 'worker');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('d3418f21-7668-4f8b-8185-e073fcdab438', 'worker.reminder.write', '管理提醒', '创建或更新提醒', '2026-12-09 06:49:57.811029+00', 'worker');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('3a409322-60f6-4b89-9f9e-933d6ac90420', 'worker.approval.read', '查看审批', '查看审批', '2026-12-09 06:49:57.811029+00', 'worker');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('f6617904-2eec-4522-af15-f4120dd45be5', 'worker.approval.write', '处理审批', '创建或处理审批', '2026-12-09 06:49:57.811029+00', 'worker');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('6d49b783-1bc2-416b-a797-7e8b0d847d5d', 'worker.push.manage', '管理推送', '维护推送设备和推送配置', '2026-12-09 06:49:57.811029+00', 'worker');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('a6cd4400-7298-4bd7-a959-20e7e49f2d4b', 'tasks.create', '创建任务', '兼容旧任务创建 key', '2026-12-09 06:49:57.811029+00', 'worker');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('79d3dbcc-ab82-463b-a5f3-e44a45a86b92', 'tasks.assign.self', '分派给自己', '兼容旧任务自分派 key', '2026-12-09 06:49:57.811029+00', 'worker');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('3cfd9f87-ca05-4260-9cd2-a53a23eb0413', 'tasks.assign.direct_reports', '分派给直属下属', '兼容旧任务团队分派 key', '2026-12-09 06:49:57.811029+00', 'worker');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('7a9fb081-6112-4993-8884-f3145e3211ac', 'tasks.assign.all', '分派给全员', '兼容旧任务全员分派 key', '2026-12-09 06:49:57.811029+00', 'worker');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('f9471445-81c1-44f6-9037-b763670c893b', 'tasks.manage.own', '管理自己任务', '兼容旧任务个人管理 key', '2026-12-09 06:49:57.811029+00', 'worker');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('3f5d8a62-cc9e-4577-87ac-17972a99f5c4', 'tasks.manage.all', '管理全部任务', '兼容旧任务全局管理 key', '2026-12-09 06:49:57.811029+00', 'worker');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('2dafb67a-1ad0-4d40-ba9a-af21926e98f9', 'chat.read', '查看聊天', '查看聊天频道和消息', '2026-12-09 06:49:57.811029+00', 'chat');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('8710e3a6-1a53-4aeb-b548-0fe413e28851', 'chat.message.send', '发送消息', '发送聊天消息', '2026-12-09 06:49:57.811029+00', 'chat');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('5a662dd4-0d45-4800-a3c8-77359b866ac2', 'chat.channel.manage', '管理频道', '创建频道或维护频道绑定', '2026-12-09 06:49:57.811029+00', 'chat');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('521fc3f4-bda3-41ef-b917-4b227b844bda', 'chat.file.upload', '上传聊天文件', '在聊天中上传图片、视频或文件', '2026-12-09 06:49:57.811029+00', 'chat');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('943d3c27-f280-4396-8793-9606e2c4f15c', 'chat.admin', '聊天管理', '聊天服务管理员能力', '2026-12-09 06:49:57.811029+00', 'chat');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('1918bd8e-6a1c-4eaa-8bce-17ee8bf21d97', 'call.use', '使用通话', '发起和接听通话', '2026-12-09 06:49:57.811029+00', 'call');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('5293c17f-a124-4996-aef7-e52376e2d160', 'call.history.read', '查看通话记录', '查看通话历史', '2026-12-09 06:49:57.811029+00', 'call');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('34833f84-d8b4-471a-ab85-78c3dd00a658', 'call.recording', '通话录制', '兼容旧通话录制 key', '2026-12-09 06:49:57.811029+00', 'call');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('8ed432b1-0f03-4a6a-8aea-496040ffbabf', 'call.recording.read', '查看录制', '查看通话录制', '2026-12-09 06:49:57.811029+00', 'call');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('f252bc39-3552-4b91-b651-9e9dd26e0aae', 'call.recording.manage', '管理录制', '管理通话录制', '2026-12-09 06:49:57.811029+00', 'call');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('3f59e662-784d-40a8-b44e-42eabef2c223', 'call.admin', '通话管理', '通话服务管理员能力', '2026-12-09 06:49:57.811029+00', 'call');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('ee959de7-7b82-4a4a-8ffd-52f1f2e781f9', 'resource.read', '查看资料', '兼容旧资料库读取 key', '2026-12-09 06:49:57.811029+00', 'resource');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('437fac03-7acb-4574-bbaa-4a2fc256edc4', 'resource.file.read', '查看文件', '查看资料库文件', '2026-12-09 06:49:57.811029+00', 'resource');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('630a69ae-c7ae-43e2-825c-b62e010699ba', 'resource.file.upload', '上传文件', '上传资料库文件', '2026-12-09 06:49:57.811029+00', 'resource');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('8cc543d5-2319-49f8-9bea-9f869cdcf822', 'resource.file.delete', '删除文件', '删除资料库文件', '2026-12-09 06:49:57.811029+00', 'resource');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('c96edbf1-846a-48ed-a9e5-e008b9a4228e', 'resource.file.manage_acl', '管理文件权限', '维护资料库文件 ACL', '2026-12-09 06:49:57.811029+00', 'resource');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('b569e328-0d09-467b-ada5-6cb8b35fd7a8', 'resource.system_docs.read', '查看系统文档', '查看系统文档和发布说明', '2026-12-09 06:49:57.811029+00', 'resource');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('45c34e62-41d8-48bd-b2a2-1e4b3ea3383e', 'resource.admin', '资料库管理', '资料库管理员能力', '2026-12-09 06:49:57.811029+00', 'resource');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('2303950f-86d6-4750-9bb0-fe2b213ce07e', 'resources.read.all', '查看全部资料', '兼容旧资料全量读取 key', '2026-12-09 06:49:57.811029+00', 'resource');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('b2867b7f-cd1d-46cb-a3b4-ea0b28e37381', 'admin.settings', '系统设置', '兼容旧系统设置 key', '2026-12-09 06:49:57.811029+00', 'admin');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('78a4e542-b76f-4ddd-aae3-e793330b49c4', 'admin.logs', '查看日志', '兼容旧日志 key', '2026-12-09 06:49:57.811029+00', 'admin');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('3a3b7d24-cdc9-4727-ab3c-17b10ad3b518', 'admin.audit', '审计事件', '兼容旧审计 key', '2026-12-09 06:49:57.811029+00', 'admin');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('3a1a9cc7-fbc2-4167-90f6-cee412b8df88', 'admin.system.read', '查看系统', '查看系统状态和配置', '2026-12-09 06:49:57.811029+00', 'admin');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('2cbfbee9-740c-444c-a851-39784ed66a30', 'admin.system.write', '管理系统', '修改系统配置', '2026-12-09 06:49:57.811029+00', 'admin');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('516df088-8352-4e4a-b3a9-bdb1223dbf8b', 'admin.audit.view', '查看审计', '查看审计事件', '2026-12-09 06:49:57.811029+00', 'admin');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('3b5659d0-c7f7-4f78-9e06-0257b50af9e7', 'admin.logs.view', '查看日志', '查看服务日志', '2026-12-09 06:49:57.811029+00', 'admin');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('e28eb84f-12aa-44ce-8816-f9ae2688d7f4', 'admin.skills.manage', '管理关键词', '维护员工关键词标签与标签映射', '2026-12-09 06:49:57.811029+00', 'admin');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('e7bd2744-20ae-487a-8d1c-0d1088d71629', 'audit.view', '查看审计', '兼容旧权限检查 key', '2026-12-09 06:49:57.811029+00', 'admin');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('d975fcf6-8001-4d7d-bc7e-6c2b6ea581ab', 'ai.models', '模型列表', '兼容旧 AI 模型 key', '2026-12-09 06:49:57.811029+00', 'ai');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('53d46dec-d5a9-482d-9b1e-b51a559d859f', 'ai.models.read', '查看模型', '查看 AI 模型列表', '2026-12-09 06:49:57.811029+00', 'ai');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('f19e86f0-a27b-4eb1-91e3-a48dd59c313d', 'ai.upstream.manage', '管理上游', '维护 AI 上游配置', '2026-12-09 06:49:57.811029+00', 'ai');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('c7b7f176-b27f-499d-81a6-a00552519c39', 'admin.holidays.read', '查看节假日', '查看全员适用且已批准的节假日安排', '2026-12-09 06:49:58.252068+00', 'admin');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('7a4c0f4f-64f4-470e-822d-127955641f03', 'worker.call_summary_task.create_self', '通话行动项创建本人任务', '仅将本人参与通话中仍有效的待办或下一步行动创建为本人任务', '2026-12-09 06:49:58.27157+00', 'worker');
INSERT INTO public.permissions (id, key, name, description, created_at, service) VALUES ('f0e51e3a-3415-42f3-89c0-02c374b176bc', 'org.company.view_all', '查看全部公司', '跨公司(本部 / 分公司 / 子公司)查看全部人员;没有此权限只看本公司', '2026-12-09 06:49:58.625538+00', 'people');

INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', '028e259b-d7b5-4090-98e8-54e25dd4631a', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', '7523abf5-015b-4e93-9e14-9d1459b73a00', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', '1872d00a-6f80-46af-a44f-7aa0f80de351', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', '5531f7fe-e234-43ed-8b67-bc1c8e34dcea', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', 'aee06f75-6e18-4830-a53b-b3a0cca182e3', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', 'a0108293-f44b-4632-bf96-83d441191f1d', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', '590e3737-dbeb-41de-acb1-697dd3d1fbfe', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', '25b0ab7b-6c6a-4fef-807a-31632f354f62', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', '672cc3eb-a3e7-445d-8f7c-b0a88dff8236', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', 'b0958b00-0bba-4922-ba15-9ec6009dc50c', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', 'e00750cf-cf4d-4637-8a9e-a307644d82ab', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', '0a61c539-8472-4176-baae-60357984dd58', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', 'f507df61-67f0-4524-8e67-d1bcf35a2b66', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', 'ec98f71d-a484-4e2c-9d02-e64c95a5c137', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', '2bf5edd0-e6dc-4b2a-a3d3-8dc6b70cd3f8', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', '438ac5b8-0dc5-404e-b5a2-cf323e1f99cc', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', '4388b461-d2d8-4503-a5f1-64fca4b45b5c', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', '9256ab05-aad9-40da-b835-6e1f421ce91b', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', '9ced7239-94d4-431f-b752-60a2068d2cfa', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', '0dec9744-d974-40c1-a074-21d7c23633d9', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', '8cc833b0-7dbf-4ecf-88d6-adf8930771a7', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', 'e10b47be-52b3-4f97-ad59-b8ec56db7b65', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', '72f96385-2204-4c9b-9192-88311ab01a46', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', 'cdc46862-4fbd-4219-8025-c1b91189847d', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', '2735cfac-d1ed-4b83-833b-ce14f4c3ea60', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', 'd6118c5a-9992-4df9-a632-fe43c695417e', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', 'e8744eec-8916-4c95-9aeb-67f9bfa9100f', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', '0752b00d-ac0b-4043-ba0c-3bcdda16c527', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', '9975ce36-7759-4a45-b31b-e4bf5c559294', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', 'ad7bc70c-c96b-44cd-8eb2-297ff07dfec5', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', 'bf4ae5d8-512f-4c90-b3ab-3ce93e5300e8', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', 'd3418f21-7668-4f8b-8185-e073fcdab438', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', '3a409322-60f6-4b89-9f9e-933d6ac90420', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', 'f6617904-2eec-4522-af15-f4120dd45be5', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', '6d49b783-1bc2-416b-a797-7e8b0d847d5d', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', 'a6cd4400-7298-4bd7-a959-20e7e49f2d4b', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', '79d3dbcc-ab82-463b-a5f3-e44a45a86b92', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', '3cfd9f87-ca05-4260-9cd2-a53a23eb0413', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', '7a9fb081-6112-4993-8884-f3145e3211ac', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', 'f9471445-81c1-44f6-9037-b763670c893b', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', '3f5d8a62-cc9e-4577-87ac-17972a99f5c4', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', '2dafb67a-1ad0-4d40-ba9a-af21926e98f9', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', '8710e3a6-1a53-4aeb-b548-0fe413e28851', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', '5a662dd4-0d45-4800-a3c8-77359b866ac2', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', '521fc3f4-bda3-41ef-b917-4b227b844bda', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', '943d3c27-f280-4396-8793-9606e2c4f15c', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', '1918bd8e-6a1c-4eaa-8bce-17ee8bf21d97', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', '5293c17f-a124-4996-aef7-e52376e2d160', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', '34833f84-d8b4-471a-ab85-78c3dd00a658', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', '8ed432b1-0f03-4a6a-8aea-496040ffbabf', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', 'f252bc39-3552-4b91-b651-9e9dd26e0aae', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', '3f59e662-784d-40a8-b44e-42eabef2c223', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', 'ee959de7-7b82-4a4a-8ffd-52f1f2e781f9', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', '437fac03-7acb-4574-bbaa-4a2fc256edc4', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', '630a69ae-c7ae-43e2-825c-b62e010699ba', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', '8cc543d5-2319-49f8-9bea-9f869cdcf822', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', 'c96edbf1-846a-48ed-a9e5-e008b9a4228e', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', 'b569e328-0d09-467b-ada5-6cb8b35fd7a8', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', '45c34e62-41d8-48bd-b2a2-1e4b3ea3383e', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', '2303950f-86d6-4750-9bb0-fe2b213ce07e', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', 'b2867b7f-cd1d-46cb-a3b4-ea0b28e37381', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', '78a4e542-b76f-4ddd-aae3-e793330b49c4', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', '3a3b7d24-cdc9-4727-ab3c-17b10ad3b518', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', '3a1a9cc7-fbc2-4167-90f6-cee412b8df88', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', '2cbfbee9-740c-444c-a851-39784ed66a30', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', '516df088-8352-4e4a-b3a9-bdb1223dbf8b', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', '3b5659d0-c7f7-4f78-9e06-0257b50af9e7', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', 'e28eb84f-12aa-44ce-8816-f9ae2688d7f4', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', 'e7bd2744-20ae-487a-8d1c-0d1088d71629', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', 'd975fcf6-8001-4d7d-bc7e-6c2b6ea581ab', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', '53d46dec-d5a9-482d-9b1e-b51a559d859f', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', 'f19e86f0-a27b-4eb1-91e3-a48dd59c313d', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('b432d40f-e0eb-427c-9c1b-5f0eb66571ef', '7523abf5-015b-4e93-9e14-9d1459b73a00', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('e30cf843-ef62-4caa-b3bd-b525791c617b', '7523abf5-015b-4e93-9e14-9d1459b73a00', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('17ddb4e0-af33-455e-a782-5e202cacaed9', '7523abf5-015b-4e93-9e14-9d1459b73a00', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', '7523abf5-015b-4e93-9e14-9d1459b73a00', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', '7523abf5-015b-4e93-9e14-9d1459b73a00', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('b432d40f-e0eb-427c-9c1b-5f0eb66571ef', '1872d00a-6f80-46af-a44f-7aa0f80de351', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('e30cf843-ef62-4caa-b3bd-b525791c617b', '1872d00a-6f80-46af-a44f-7aa0f80de351', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('17ddb4e0-af33-455e-a782-5e202cacaed9', '1872d00a-6f80-46af-a44f-7aa0f80de351', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', '1872d00a-6f80-46af-a44f-7aa0f80de351', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', '1872d00a-6f80-46af-a44f-7aa0f80de351', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('e30cf843-ef62-4caa-b3bd-b525791c617b', '25b0ab7b-6c6a-4fef-807a-31632f354f62', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('17ddb4e0-af33-455e-a782-5e202cacaed9', '25b0ab7b-6c6a-4fef-807a-31632f354f62', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', '25b0ab7b-6c6a-4fef-807a-31632f354f62', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', '25b0ab7b-6c6a-4fef-807a-31632f354f62', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('e30cf843-ef62-4caa-b3bd-b525791c617b', 'b0958b00-0bba-4922-ba15-9ec6009dc50c', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('17ddb4e0-af33-455e-a782-5e202cacaed9', 'b0958b00-0bba-4922-ba15-9ec6009dc50c', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', 'b0958b00-0bba-4922-ba15-9ec6009dc50c', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', 'b0958b00-0bba-4922-ba15-9ec6009dc50c', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('e30cf843-ef62-4caa-b3bd-b525791c617b', '0a61c539-8472-4176-baae-60357984dd58', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('17ddb4e0-af33-455e-a782-5e202cacaed9', '0a61c539-8472-4176-baae-60357984dd58', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', '0a61c539-8472-4176-baae-60357984dd58', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', '0a61c539-8472-4176-baae-60357984dd58', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', 'f507df61-67f0-4524-8e67-d1bcf35a2b66', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', 'f507df61-67f0-4524-8e67-d1bcf35a2b66', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('e30cf843-ef62-4caa-b3bd-b525791c617b', 'ec98f71d-a484-4e2c-9d02-e64c95a5c137', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('17ddb4e0-af33-455e-a782-5e202cacaed9', 'ec98f71d-a484-4e2c-9d02-e64c95a5c137', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', 'ec98f71d-a484-4e2c-9d02-e64c95a5c137', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', 'ec98f71d-a484-4e2c-9d02-e64c95a5c137', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', '2bf5edd0-e6dc-4b2a-a3d3-8dc6b70cd3f8', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', '2bf5edd0-e6dc-4b2a-a3d3-8dc6b70cd3f8', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('17ddb4e0-af33-455e-a782-5e202cacaed9', '438ac5b8-0dc5-404e-b5a2-cf323e1f99cc', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', '438ac5b8-0dc5-404e-b5a2-cf323e1f99cc', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', '438ac5b8-0dc5-404e-b5a2-cf323e1f99cc', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', '4388b461-d2d8-4503-a5f1-64fca4b45b5c', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', '4388b461-d2d8-4503-a5f1-64fca4b45b5c', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('e30cf843-ef62-4caa-b3bd-b525791c617b', '9256ab05-aad9-40da-b835-6e1f421ce91b', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('17ddb4e0-af33-455e-a782-5e202cacaed9', '9256ab05-aad9-40da-b835-6e1f421ce91b', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', '9256ab05-aad9-40da-b835-6e1f421ce91b', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', '9256ab05-aad9-40da-b835-6e1f421ce91b', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', '9ced7239-94d4-431f-b752-60a2068d2cfa', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', '9ced7239-94d4-431f-b752-60a2068d2cfa', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('e30cf843-ef62-4caa-b3bd-b525791c617b', '0dec9744-d974-40c1-a074-21d7c23633d9', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('17ddb4e0-af33-455e-a782-5e202cacaed9', '0dec9744-d974-40c1-a074-21d7c23633d9', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', '0dec9744-d974-40c1-a074-21d7c23633d9', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', '0dec9744-d974-40c1-a074-21d7c23633d9', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('e30cf843-ef62-4caa-b3bd-b525791c617b', '8cc833b0-7dbf-4ecf-88d6-adf8930771a7', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('17ddb4e0-af33-455e-a782-5e202cacaed9', '8cc833b0-7dbf-4ecf-88d6-adf8930771a7', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', '8cc833b0-7dbf-4ecf-88d6-adf8930771a7', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', '8cc833b0-7dbf-4ecf-88d6-adf8930771a7', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('b432d40f-e0eb-427c-9c1b-5f0eb66571ef', '72f96385-2204-4c9b-9192-88311ab01a46', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('e30cf843-ef62-4caa-b3bd-b525791c617b', '72f96385-2204-4c9b-9192-88311ab01a46', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('17ddb4e0-af33-455e-a782-5e202cacaed9', '72f96385-2204-4c9b-9192-88311ab01a46', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', '72f96385-2204-4c9b-9192-88311ab01a46', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', '72f96385-2204-4c9b-9192-88311ab01a46', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('17ddb4e0-af33-455e-a782-5e202cacaed9', 'cdc46862-4fbd-4219-8025-c1b91189847d', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', 'cdc46862-4fbd-4219-8025-c1b91189847d', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', 'cdc46862-4fbd-4219-8025-c1b91189847d', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('17ddb4e0-af33-455e-a782-5e202cacaed9', '2735cfac-d1ed-4b83-833b-ce14f4c3ea60', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', '2735cfac-d1ed-4b83-833b-ce14f4c3ea60', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', '2735cfac-d1ed-4b83-833b-ce14f4c3ea60', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('17ddb4e0-af33-455e-a782-5e202cacaed9', 'd6118c5a-9992-4df9-a632-fe43c695417e', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', 'd6118c5a-9992-4df9-a632-fe43c695417e', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', 'd6118c5a-9992-4df9-a632-fe43c695417e', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', 'e8744eec-8916-4c95-9aeb-67f9bfa9100f', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', 'e8744eec-8916-4c95-9aeb-67f9bfa9100f', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('e30cf843-ef62-4caa-b3bd-b525791c617b', '0752b00d-ac0b-4043-ba0c-3bcdda16c527', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('17ddb4e0-af33-455e-a782-5e202cacaed9', '0752b00d-ac0b-4043-ba0c-3bcdda16c527', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', '0752b00d-ac0b-4043-ba0c-3bcdda16c527', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', '0752b00d-ac0b-4043-ba0c-3bcdda16c527', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('17ddb4e0-af33-455e-a782-5e202cacaed9', '9975ce36-7759-4a45-b31b-e4bf5c559294', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', '9975ce36-7759-4a45-b31b-e4bf5c559294', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', '9975ce36-7759-4a45-b31b-e4bf5c559294', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', 'ad7bc70c-c96b-44cd-8eb2-297ff07dfec5', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', 'ad7bc70c-c96b-44cd-8eb2-297ff07dfec5', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('e30cf843-ef62-4caa-b3bd-b525791c617b', 'bf4ae5d8-512f-4c90-b3ab-3ce93e5300e8', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('17ddb4e0-af33-455e-a782-5e202cacaed9', 'bf4ae5d8-512f-4c90-b3ab-3ce93e5300e8', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', 'bf4ae5d8-512f-4c90-b3ab-3ce93e5300e8', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', 'bf4ae5d8-512f-4c90-b3ab-3ce93e5300e8', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('17ddb4e0-af33-455e-a782-5e202cacaed9', 'd3418f21-7668-4f8b-8185-e073fcdab438', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', 'd3418f21-7668-4f8b-8185-e073fcdab438', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', 'd3418f21-7668-4f8b-8185-e073fcdab438', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('17ddb4e0-af33-455e-a782-5e202cacaed9', '3a409322-60f6-4b89-9f9e-933d6ac90420', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', '3a409322-60f6-4b89-9f9e-933d6ac90420', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', '3a409322-60f6-4b89-9f9e-933d6ac90420', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('17ddb4e0-af33-455e-a782-5e202cacaed9', 'f6617904-2eec-4522-af15-f4120dd45be5', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', 'f6617904-2eec-4522-af15-f4120dd45be5', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', 'f6617904-2eec-4522-af15-f4120dd45be5', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('17ddb4e0-af33-455e-a782-5e202cacaed9', 'a6cd4400-7298-4bd7-a959-20e7e49f2d4b', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', 'a6cd4400-7298-4bd7-a959-20e7e49f2d4b', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', 'a6cd4400-7298-4bd7-a959-20e7e49f2d4b', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('17ddb4e0-af33-455e-a782-5e202cacaed9', '3cfd9f87-ca05-4260-9cd2-a53a23eb0413', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', '7a9fb081-6112-4993-8884-f3145e3211ac', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', '7a9fb081-6112-4993-8884-f3145e3211ac', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('e30cf843-ef62-4caa-b3bd-b525791c617b', 'f9471445-81c1-44f6-9037-b763670c893b', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('17ddb4e0-af33-455e-a782-5e202cacaed9', 'f9471445-81c1-44f6-9037-b763670c893b', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', '3f5d8a62-cc9e-4577-87ac-17972a99f5c4', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', '3f5d8a62-cc9e-4577-87ac-17972a99f5c4', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('e30cf843-ef62-4caa-b3bd-b525791c617b', '2dafb67a-1ad0-4d40-ba9a-af21926e98f9', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('17ddb4e0-af33-455e-a782-5e202cacaed9', '2dafb67a-1ad0-4d40-ba9a-af21926e98f9', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', '2dafb67a-1ad0-4d40-ba9a-af21926e98f9', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', '2dafb67a-1ad0-4d40-ba9a-af21926e98f9', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('b432d40f-e0eb-427c-9c1b-5f0eb66571ef', '8710e3a6-1a53-4aeb-b548-0fe413e28851', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('e30cf843-ef62-4caa-b3bd-b525791c617b', '8710e3a6-1a53-4aeb-b548-0fe413e28851', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('17ddb4e0-af33-455e-a782-5e202cacaed9', '8710e3a6-1a53-4aeb-b548-0fe413e28851', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', '8710e3a6-1a53-4aeb-b548-0fe413e28851', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', '8710e3a6-1a53-4aeb-b548-0fe413e28851', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', '5a662dd4-0d45-4800-a3c8-77359b866ac2', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', '5a662dd4-0d45-4800-a3c8-77359b866ac2', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('e30cf843-ef62-4caa-b3bd-b525791c617b', '521fc3f4-bda3-41ef-b917-4b227b844bda', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('17ddb4e0-af33-455e-a782-5e202cacaed9', '521fc3f4-bda3-41ef-b917-4b227b844bda', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', '521fc3f4-bda3-41ef-b917-4b227b844bda', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', '521fc3f4-bda3-41ef-b917-4b227b844bda', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('e30cf843-ef62-4caa-b3bd-b525791c617b', '1918bd8e-6a1c-4eaa-8bce-17ee8bf21d97', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('17ddb4e0-af33-455e-a782-5e202cacaed9', '1918bd8e-6a1c-4eaa-8bce-17ee8bf21d97', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', '1918bd8e-6a1c-4eaa-8bce-17ee8bf21d97', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', '1918bd8e-6a1c-4eaa-8bce-17ee8bf21d97', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('e30cf843-ef62-4caa-b3bd-b525791c617b', '5293c17f-a124-4996-aef7-e52376e2d160', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('17ddb4e0-af33-455e-a782-5e202cacaed9', '5293c17f-a124-4996-aef7-e52376e2d160', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', '5293c17f-a124-4996-aef7-e52376e2d160', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', '5293c17f-a124-4996-aef7-e52376e2d160', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', '34833f84-d8b4-471a-ab85-78c3dd00a658', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', '34833f84-d8b4-471a-ab85-78c3dd00a658', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', '8ed432b1-0f03-4a6a-8aea-496040ffbabf', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', '8ed432b1-0f03-4a6a-8aea-496040ffbabf', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('e30cf843-ef62-4caa-b3bd-b525791c617b', 'ee959de7-7b82-4a4a-8ffd-52f1f2e781f9', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('17ddb4e0-af33-455e-a782-5e202cacaed9', 'ee959de7-7b82-4a4a-8ffd-52f1f2e781f9', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', 'ee959de7-7b82-4a4a-8ffd-52f1f2e781f9', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', 'ee959de7-7b82-4a4a-8ffd-52f1f2e781f9', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('e30cf843-ef62-4caa-b3bd-b525791c617b', '437fac03-7acb-4574-bbaa-4a2fc256edc4', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('17ddb4e0-af33-455e-a782-5e202cacaed9', '437fac03-7acb-4574-bbaa-4a2fc256edc4', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', '437fac03-7acb-4574-bbaa-4a2fc256edc4', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', '437fac03-7acb-4574-bbaa-4a2fc256edc4', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('e30cf843-ef62-4caa-b3bd-b525791c617b', '630a69ae-c7ae-43e2-825c-b62e010699ba', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('17ddb4e0-af33-455e-a782-5e202cacaed9', '630a69ae-c7ae-43e2-825c-b62e010699ba', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', '630a69ae-c7ae-43e2-825c-b62e010699ba', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', '630a69ae-c7ae-43e2-825c-b62e010699ba', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', '8cc543d5-2319-49f8-9bea-9f869cdcf822', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', '8cc543d5-2319-49f8-9bea-9f869cdcf822', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', 'c96edbf1-846a-48ed-a9e5-e008b9a4228e', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', 'c96edbf1-846a-48ed-a9e5-e008b9a4228e', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('e30cf843-ef62-4caa-b3bd-b525791c617b', 'b569e328-0d09-467b-ada5-6cb8b35fd7a8', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('17ddb4e0-af33-455e-a782-5e202cacaed9', 'b569e328-0d09-467b-ada5-6cb8b35fd7a8', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', 'b569e328-0d09-467b-ada5-6cb8b35fd7a8', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', 'b569e328-0d09-467b-ada5-6cb8b35fd7a8', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', '2303950f-86d6-4750-9bb0-fe2b213ce07e', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', '2303950f-86d6-4750-9bb0-fe2b213ce07e', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', 'e7bd2744-20ae-487a-8d1c-0d1088d71629', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', 'e7bd2744-20ae-487a-8d1c-0d1088d71629', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('e30cf843-ef62-4caa-b3bd-b525791c617b', 'd975fcf6-8001-4d7d-bc7e-6c2b6ea581ab', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('17ddb4e0-af33-455e-a782-5e202cacaed9', 'd975fcf6-8001-4d7d-bc7e-6c2b6ea581ab', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', 'd975fcf6-8001-4d7d-bc7e-6c2b6ea581ab', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', 'd975fcf6-8001-4d7d-bc7e-6c2b6ea581ab', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('e30cf843-ef62-4caa-b3bd-b525791c617b', '53d46dec-d5a9-482d-9b1e-b51a559d859f', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('17ddb4e0-af33-455e-a782-5e202cacaed9', '53d46dec-d5a9-482d-9b1e-b51a559d859f', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', '53d46dec-d5a9-482d-9b1e-b51a559d859f', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', '53d46dec-d5a9-482d-9b1e-b51a559d859f', '2026-12-09 06:49:57.811029+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', 'c7b7f176-b27f-499d-81a6-a00552519c39', '2026-12-09 06:49:58.252068+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', 'c7b7f176-b27f-499d-81a6-a00552519c39', '2026-12-09 06:49:58.252068+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', 'c7b7f176-b27f-499d-81a6-a00552519c39', '2026-12-09 06:49:58.252068+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('17ddb4e0-af33-455e-a782-5e202cacaed9', 'c7b7f176-b27f-499d-81a6-a00552519c39', '2026-12-09 06:49:58.252068+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('e30cf843-ef62-4caa-b3bd-b525791c617b', 'c7b7f176-b27f-499d-81a6-a00552519c39', '2026-12-09 06:49:58.252068+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('e30cf843-ef62-4caa-b3bd-b525791c617b', 'f6617904-2eec-4522-af15-f4120dd45be5', '2026-12-09 06:49:58.270514+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', '7a4c0f4f-64f4-470e-822d-127955641f03', '2026-12-09 06:49:58.27157+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', '7a4c0f4f-64f4-470e-822d-127955641f03', '2026-12-09 06:49:58.27157+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('1912ecfb-f244-424e-8960-26aac9c73fca', '7a4c0f4f-64f4-470e-822d-127955641f03', '2026-12-09 06:49:58.27157+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('17ddb4e0-af33-455e-a782-5e202cacaed9', '7a4c0f4f-64f4-470e-822d-127955641f03', '2026-12-09 06:49:58.27157+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('e30cf843-ef62-4caa-b3bd-b525791c617b', '7a4c0f4f-64f4-470e-822d-127955641f03', '2026-12-09 06:49:58.27157+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('3787a885-0f1b-4d14-9905-d926bdc57b6c', 'f0e51e3a-3415-42f3-89c0-02c374b176bc', '2026-12-09 06:49:58.625538+00');
INSERT INTO public.role_permissions (role_id, permission_id, created_at) VALUES ('34d130db-3d43-44c0-9594-96826b6938bd', 'f0e51e3a-3415-42f3-89c0-02c374b176bc', '2026-12-09 06:49:58.625538+00');

