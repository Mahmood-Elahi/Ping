-- Align retention with stored-date provenance and report source-sync write classes.
-- This migration replaces function definitions. It does not invoke either RPC.
begin;

create or replace function public.job_retention_age_timestamp(
    p_posted text, p_platform text, p_date_basis text, p_first_seen timestamptz,
    p_date_errors jsonb
)
returns timestamptz
language sql
immutable
set search_path = public, pg_temp
as $$
    select case
        when p_posted is not null then
            case when p_date_basis = 'unverified'
                      or (p_date_basis is null and split_part(p_platform, ':', 1) = 'lever')
                then null
                -- Preserve the semantics of the existing expression index.
                -- Only normalized timestamps with a valid hour and UTC offset
                -- may qualify as trusted evidence.
                when btrim(p_posted) ~ '^\d{4}-\d{2}-\d{2}([T ]([01]\d|2[0-3]):[0-5]\d(:[0-5]\d(\.\d+)?)?(Z|[+-](0\d|1[0-5])(:?[0-5]\d)?))?$'
                then public.job_retention_source_timestamp(p_posted)
            end
        when exists (
            select 1
            from jsonb_array_elements(
                case when jsonb_typeof(p_date_errors) = 'array' then p_date_errors
                     else '[]'::jsonb end
            ) as item(error)
            where (jsonb_typeof(item.error) = 'string' and starts_with(item.error #>> '{}', 'source_posted_at:'))
               or (item.error->>'field' = 'source_posted_at'
                   and item.error->>'reason' in ('unparseable', 'future_date'))
        ) then null
        else p_first_seen
    end
$$;

revoke all on function public.job_retention_age_timestamp(text,text,text,timestamptz,jsonb)
    from public, anon, authenticated;
grant execute on function public.job_retention_age_timestamp(text,text,text,timestamptz,jsonb)
    to service_role;

create or replace function public.maintain_student_job_retention(
    p_execute boolean,
    p_as_of timestamptz,
    p_max_job_age_days integer,
    p_drop_stale boolean,
    p_removed_job_retention_days integer,
    p_sync_history_retention_days integer,
    p_batch_size integer
)
returns jsonb
language plpgsql
security definer
set search_path = public, pg_temp
as $$
declare
    v_reviewed_plan text;
    v_removed_closed bigint := 0;
    v_untrusted bigint := 0;
    v_over_age bigint := 0;
    v_protected bigint := 0;
    v_total_candidates bigint := 0;
    v_total_deletable bigint := 0;
    v_scope_rows bigint := 0;
    v_removed_cutoff timestamptz := p_as_of - p_removed_job_retention_days * interval '24 hours';
    v_age_cutoff timestamptz := p_as_of - p_max_job_age_days * interval '24 hours';
    v_old_sessions bigint := 0;
    v_old_source_syncs bigint := 0;
    v_current_jobs bigint;
    v_current_scope_rows bigint;
    v_current_sessions bigint;
    v_current_source_syncs bigint;
    v_jobs_deleted bigint := 0;
    v_scope_rows_deleted bigint := 0;
    v_sessions_deleted bigint := 0;
    v_source_syncs_deleted bigint := 0;
    v_sync_chunks_deleted bigint := 0;
    v_sync_stage_deleted bigint := 0;
begin
    if p_execute is null or p_as_of is null or p_drop_stale is null then
        raise exception 'execution mode, reference time, and stale policy are required';
    end if;
    if p_max_job_age_days is null or p_removed_job_retention_days is null
       or p_sync_history_retention_days is null or p_batch_size is null
       or p_max_job_age_days < 1
       or p_removed_job_retention_days < 0
       or p_sync_history_retention_days < 1
       or p_batch_size < 1
       or p_batch_size > 5000 then
        raise exception 'invalid retention policy or batch size';
    end if;

    if p_execute then
        v_reviewed_plan := nullif(current_setting('ping.retention_reviewed_plan', true), '');
        -- PostgREST connects as authenticator, even when it sets service_role.
        -- This check uses the login identity rather than the definer's role.
        if session_user <> 'postgres' or v_reviewed_plan is null then
            raise exception 'retention execution requires a reviewed plan in a direct postgres session'
                using errcode = '42501';
        end if;
        perform pg_advisory_xact_lock(hashtextextended('student_job_retention', 0));
        if public.maintain_student_job_retention(
            false, p_as_of, p_max_job_age_days, p_drop_stale,
            p_removed_job_retention_days, p_sync_history_retention_days, p_batch_size
        ) is distinct from v_reviewed_plan::jsonb then
            raise exception 'retention plan changed; review a fresh dry run';
        end if;
        perform set_config('ping.retention_reviewed_plan', '', true);
        drop table pg_temp.job_retention_candidates, pg_temp.sync_retention_candidates;
    end if;

    create temporary table job_retention_candidates (
        id uuid primary key,
        source_key text not null,
        bucket text not null
    ) on commit drop;

    create temporary table sync_retention_candidates (
        sync_id uuid primary key
    ) on commit drop;

    -- p_drop_stale remains in the public signature for older clients.
    -- Cached posting bands may never authorize physical deletion.
    if p_execute then
        -- Reserve independent budgets. Lock the canonical rows before deleting
        -- them so a concurrent refresh cannot change the selected age/status.
        -- The application FK also rejects a concurrent application link.
        insert into pg_temp.job_retention_candidates (id, source_key, bucket)
        select job.id, job.source_key, 'removed_closed'
        from public.tracked_jobs job
        where job.lifecycle_status = 'removed' and job.status = 'closed'
            and coalesce(job.removed_at, job.last_seen_at, job.first_seen_at) <= v_removed_cutoff
          and not exists (select 1 from public.applications app where app.job_id = job.id)
          and (select count(*) from public.tracked_job_source_scopes owner
               where owner.source_key = job.source_key) <= p_batch_size
        order by coalesce(job.removed_at, job.last_seen_at, job.first_seen_at), job.source_key
        limit p_batch_size
        for update of job skip locked;

        insert into pg_temp.job_retention_candidates (id, source_key, bucket)
        select job.id, job.source_key, 'over_60_days'
        from public.tracked_jobs job
        where (
            (job.source_posted_at is null and job.first_seen_at < v_age_cutoff)
            or (nullif(btrim(job.source_posted_at), '') is not null
                and public.job_retention_source_timestamp(job.source_posted_at) < v_age_cutoff)
          )
          and public.job_retention_age_timestamp(
              job.source_posted_at, job.source_platform, job.raw_data->>'posting_date_basis',
              job.first_seen_at, job.date_parse_errors
          ) < v_age_cutoff
          and not (job.lifecycle_status = 'removed' and job.status = 'closed'
            and coalesce(job.removed_at, job.last_seen_at, job.first_seen_at) <= v_removed_cutoff)
          and not exists (select 1 from public.applications app where app.job_id = job.id)
          and (select count(*) from public.tracked_job_source_scopes owner
               where owner.source_key = job.source_key) <= p_batch_size
        order by job.source_key
        limit p_batch_size
        for update of job skip locked;

        -- A canonical deletion cascades to its source ownership. Each bucket
        -- independently bounds those child rows as well as canonical rows.
        with ownership_counts as (
            select candidate.id, candidate.bucket, candidate.source_key,
                   count(owner.ownership_key) as ownership_rows
            from pg_temp.job_retention_candidates candidate
            left join public.tracked_job_source_scopes owner
              on owner.source_key = candidate.source_key
            group by candidate.id, candidate.bucket, candidate.source_key
        ), bounded as (
            select id
            from (
                select id, ownership_rows,
                    sum(ownership_rows) over (
                        partition by bucket order by source_key
                        rows between unbounded preceding and current row
                    ) as running_ownership_rows
                from ownership_counts
                where ownership_rows <= p_batch_size
            ) ranked
            where running_ownership_rows <= p_batch_size
        )
        delete from pg_temp.job_retention_candidates candidate
        where not exists (select 1 from bounded where bounded.id = candidate.id);
    else
        -- Use the same age and closure evidence for the exact dry-run counts.
        insert into pg_temp.job_retention_candidates (id, source_key, bucket)
        select job.id, job.source_key,
            case when app.job_id is not null then 'protected_by_application'
                 else eligibility.bucket end
        from public.tracked_jobs job
        cross join lateral (select case
            when job.lifecycle_status = 'removed' and job.status = 'closed'
            and coalesce(job.removed_at, job.last_seen_at, job.first_seen_at) <= v_removed_cutoff then 'removed_closed'
            when public.job_retention_age_timestamp(
              job.source_posted_at, job.source_platform, job.raw_data->>'posting_date_basis',
              job.first_seen_at, job.date_parse_errors
          ) < v_age_cutoff then 'over_60_days'
        end as bucket) eligibility
        left join lateral (
            select job_id from public.applications where job_id = job.id limit 1
        ) app on true
        where eligibility.bucket is not null;

        select count(*) into v_untrusted
        from public.tracked_jobs job
        where nullif(btrim(job.source_posted_at), '') is not null
          and public.job_retention_source_timestamp(job.source_posted_at) < v_age_cutoff
          and public.job_retention_age_timestamp(
              job.source_posted_at, job.source_platform, job.raw_data->>'posting_date_basis',
              job.first_seen_at, job.date_parse_errors
          ) is null;
    end if;

    select
        count(*) filter (where bucket = 'removed_closed'),
        count(*) filter (where bucket = 'over_60_days'),
        count(*) filter (where bucket = 'protected_by_application'),
        count(*),
        count(*) filter (where bucket <> 'protected_by_application')
    into v_removed_closed, v_over_age, v_protected,
         v_total_candidates, v_total_deletable
    from pg_temp.job_retention_candidates;

    select count(*) into v_scope_rows
    from public.tracked_job_source_scopes owner
    join pg_temp.job_retention_candidates candidate using (source_key)
    where candidate.bucket <> 'protected_by_application';

    if not p_execute then
        select count(*) into v_old_sessions
        from public.job_sync_sessions session
        where session.status = 'finalized'
          and coalesce(session.finalized_at, session.updated_at, session.created_at)
              < p_as_of - make_interval(days => p_sync_history_retention_days);

        select count(*) into v_old_source_syncs
        from public.scan_source_syncs source_sync
        where source_sync.completed_at
                  < p_as_of - make_interval(days => p_sync_history_retention_days)
          and not exists (
              select 1 from public.job_sync_sessions active
              where active.scan_id = source_sync.scan_id
                and active.status = 'staging'
          );

        select count(*) into v_current_jobs from public.tracked_jobs;
        select count(*) into v_current_scope_rows from public.tracked_job_source_scopes;
        select count(*) into v_current_sessions from public.job_sync_sessions;
        select count(*) into v_current_source_syncs from public.scan_source_syncs;
    else
        delete from public.tracked_jobs job
        using pg_temp.job_retention_candidates candidate
        where job.id = candidate.id;
        get diagnostics v_jobs_deleted = row_count;
        v_scope_rows_deleted := v_scope_rows;

        insert into pg_temp.sync_retention_candidates (sync_id)
        select session.sync_id
        from public.job_sync_sessions session
        where session.status = 'finalized'
          and coalesce(session.finalized_at, session.updated_at, session.created_at)
              < p_as_of - make_interval(days => p_sync_history_retention_days)
        order by coalesce(session.finalized_at, session.updated_at, session.created_at),
                 session.sync_id
        limit p_batch_size;

        -- Finalized sessions normally have no staged children. If interrupted
        -- historical state does, drain each child table in bounded pieces and
        -- delete the parent only after its children are gone. Staging sessions
        -- are never selected.
        with batch as (
            select staged.ctid
            from public.job_sync_stage staged
            join pg_temp.sync_retention_candidates candidate using (sync_id)
            order by staged.sync_id, staged.source_key
            limit p_batch_size
        )
        delete from public.job_sync_stage staged
        using batch
        where staged.ctid = batch.ctid;
        get diagnostics v_sync_stage_deleted = row_count;

        with batch as (
            select chunk.ctid
            from public.job_sync_chunks chunk
            join pg_temp.sync_retention_candidates candidate using (sync_id)
            order by chunk.sync_id, chunk.chunk_number
            limit p_batch_size
        )
        delete from public.job_sync_chunks chunk
        using batch
        where chunk.ctid = batch.ctid;
        get diagnostics v_sync_chunks_deleted = row_count;

        delete from public.job_sync_sessions session
        using pg_temp.sync_retention_candidates candidate
        where session.sync_id = candidate.sync_id
          and not exists (
              select 1 from public.job_sync_stage staged
              where staged.sync_id = session.sync_id
          )
          and not exists (
              select 1 from public.job_sync_chunks chunk
              where chunk.sync_id = session.sync_id
          );
        get diagnostics v_sessions_deleted = row_count;
        v_old_sessions := (
            select count(*) from pg_temp.sync_retention_candidates
        );

        with batch as (
            select source_sync.scan_id, source_sync.company, source_sync.source_scope
            from public.scan_source_syncs source_sync
            where source_sync.completed_at
                      < p_as_of - make_interval(days => p_sync_history_retention_days)
              and not exists (
                  select 1 from public.job_sync_sessions active
                  where active.scan_id = source_sync.scan_id
                    and active.status = 'staging'
              )
            order by source_sync.completed_at, source_sync.scan_id,
                     source_sync.company, source_sync.source_scope
            limit p_batch_size
        )
        delete from public.scan_source_syncs source_sync
        using batch
        where source_sync.scan_id = batch.scan_id
          and source_sync.company = batch.company
          and source_sync.source_scope = batch.source_scope;
        get diagnostics v_source_syncs_deleted = row_count;
        v_old_source_syncs := v_source_syncs_deleted;
    end if;

    return jsonb_build_object(
        'review_protocol', 'admin-reviewed-plan-v1',
        'dry_run', not p_execute,
        'policy', jsonb_build_object(
            'as_of_utc', p_as_of at time zone 'UTC',
            'max_job_age_days', p_max_job_age_days,
            'removed_job_retention_days', p_removed_job_retention_days,
            'sync_history_retention_days', p_sync_history_retention_days
        ),
        'counts_complete', not p_execute,
        'batch_size', p_batch_size,
        'job_bucket_batch_sizes', jsonb_build_object(
            'removed_closed', p_batch_size, 'over_60_days', p_batch_size
        ),
        'before', jsonb_build_object(
            'removed_closed', v_removed_closed,
            'stale', 0,
            'untrusted_old_posting_dates', case when not p_execute then v_untrusted end,
            'over_60_days', v_over_age,
            'protected_by_application', v_protected,
            'total_unique_job_candidates', v_total_candidates,
            'total_jobs_deletable', v_total_deletable,
            'tracked_job_source_scope_rows_affected', v_scope_rows,
            'old_sync_sessions', v_old_sessions,
            'old_scan_source_syncs', v_old_source_syncs,
            'current_tracked_jobs', v_current_jobs,
            'current_tracked_job_source_scope_rows', v_current_scope_rows,
            'current_job_sync_sessions', v_current_sessions,
            'current_scan_source_syncs', v_current_source_syncs
        ),
        'deleted', jsonb_build_object(
            'tracked_jobs', v_jobs_deleted,
            'tracked_job_source_scope_rows', v_scope_rows_deleted,
            'job_sync_sessions', v_sessions_deleted,
            'job_sync_chunks', v_sync_chunks_deleted,
            'job_sync_stage', v_sync_stage_deleted,
            'scan_source_syncs', v_source_syncs_deleted
        ),
        'after', case when p_execute then jsonb_build_object(
            'selected_job_candidates_remaining',
                greatest(v_total_deletable - v_jobs_deleted, 0),
            'selected_old_sync_sessions_remaining',
                greatest(v_old_sessions - v_sessions_deleted, 0),
            'selected_old_scan_source_syncs_remaining',
                greatest(v_old_source_syncs - v_source_syncs_deleted, 0)
        ) else jsonb_build_object(
            'removed_closed', v_removed_closed,
            'stale', 0,
            'untrusted_old_posting_dates', case when not p_execute then v_untrusted end,
            'over_60_days', v_over_age,
            'protected_by_application', v_protected,
            'total_unique_job_candidates', v_total_candidates,
            'total_jobs_deletable', v_total_deletable,
            'tracked_job_source_scope_rows_affected', v_scope_rows,
            'old_sync_sessions', v_old_sessions,
            'old_scan_source_syncs', v_old_source_syncs,
            'current_tracked_jobs', v_current_jobs,
            'current_tracked_job_source_scope_rows', v_current_scope_rows,
            'current_job_sync_sessions', v_current_sessions,
            'current_scan_source_syncs', v_current_source_syncs
        ) end
    );
end;
$$;

revoke all on function public.maintain_student_job_retention(
    boolean,timestamptz,integer,boolean,integer,integer,integer
) from public, anon, authenticated;
grant execute on function public.maintain_student_job_retention(
    boolean,timestamptz,integer,boolean,integer,integer,integer
) to service_role;

comment on function public.maintain_student_job_retention(
    boolean,timestamptz,integer,boolean,integer,integer,integer
) is
    'Dry-runs or executes bounded local retention without creating source-absence evidence; application-linked jobs and active sync sessions are protected.';

create or replace function public.finalize_student_job_source_sync(p_sync_id uuid)
returns jsonb
language plpgsql
security definer
set search_path = public, extensions, pg_temp
as $$
declare
    v_session public.job_sync_sessions%rowtype;
    v_chunks integer; v_rows bigint; v_bytes bigint; v_stage_rows bigint;
    v_inserted integer := 0; v_updated integer := 0; v_heartbeat integer := 0;
    v_missing_incremented integer := 0; v_closed integer := 0; v_result jsonb;
    v_canonical_updated integer := 0;
begin
    -- Other scopes can finalize concurrently. Physical retention takes the
    -- exclusive side so eligibility and cascade deletion cannot race a refresh.
    perform pg_advisory_xact_lock_shared(hashtextextended('student_job_retention', 0));
    select * into v_session from public.job_sync_sessions where sync_id = p_sync_id;
    if not found then raise exception 'unknown sync ID'; end if;

    -- Use the existing retirement mutex identity so finalization and explicit
    -- retirement cannot mutate the same logical source scope concurrently.
    -- Unrelated scopes remain independent.
    perform pg_advisory_xact_lock(hashtextextended(
        'retire:' || v_session.source_scope_key, 0
    ));
    select * into v_session from public.job_sync_sessions
    where sync_id = p_sync_id for update;
    if v_session.status = 'finalized' then
        return v_session.result || jsonb_build_object('replayed', true);
    end if;
    select result into v_result from public.scan_source_syncs
    where scan_id = v_session.scan_id and company = v_session.company
      and source_scope = v_session.source_scope;
    if found then
        update public.job_sync_sessions set status='finalized', result=v_result,
            finalized_at=now(), updated_at=now() where sync_id=p_sync_id;
        delete from public.job_sync_chunks where sync_id=p_sync_id;
        delete from public.job_sync_stage where sync_id=p_sync_id;
        return v_result || jsonb_build_object('replayed', true);
    end if;
    if exists (
        select 1 from public.source_scope_retirements retirement
        where retirement.source_scope_key=v_session.source_scope_key
    ) then
        raise exception 'cannot finalize a retired source scope';
    end if;
    if exists (
        select 1 from public.job_sync_sessions newer
        where newer.source_scope_key=v_session.source_scope_key
          and newer.status='finalized'
          and newer.sync_id<>p_sync_id
          and row(newer.seen_at,newer.created_at) >
              row(v_session.seen_at,v_session.created_at)
    ) then
        raise exception 'cannot finalize a source scope after a newer observation';
    end if;
    select count(*), coalesce(sum(row_count),0), coalesce(sum(payload_bytes),0)
      into v_chunks,v_rows,v_bytes from public.job_sync_chunks where sync_id=p_sync_id;
    select count(*) into v_stage_rows from public.job_sync_stage where sync_id=p_sync_id;
    if v_chunks<>v_session.expected_chunks or v_rows<>v_session.expected_rows
       or v_bytes<>v_session.expected_bytes or v_stage_rows<>v_session.expected_rows then
        raise exception 'cannot finalize an incomplete staged synchronization';
    end if;

    -- Insert first so an exact cross-scope match that races this transaction
    -- goes through the same conditional update as any other existing row.
    insert into public.tracked_jobs (
        source_key, company, source_scope, title, location, department, apply_url,
        source_url, source_platform, primary_category, matched_categories,
        relevance_score, relevance_band, positive_signals, negative_signals,
        location_status, source_updated_at, source_posted_at, source_closes_at,
        first_seen_at, last_seen_at, first_seen_basis, removed_at, status,
        lifecycle_status, missing_successful_runs, freshness_age_source, age_days,
        first_seen_age_hours, freshness_band, deadline_days_remaining,
        urgency_band, urgency_score, urgency_reasons, date_parse_errors,
        is_ranked_output, raw_data
    ) select source_key,company,source_scope,title,location,department,apply_url,
        source_url,source_platform,primary_category,matched_categories,
        relevance_score,relevance_band,positive_signals,negative_signals,
        location_status,source_updated_at,source_posted_at,source_closes_at,
        first_seen_at,last_seen_at,first_seen_basis,removed_at,status,
        lifecycle_status,missing_successful_runs,freshness_age_source,age_days,
        first_seen_age_hours,freshness_band,deadline_days_remaining,urgency_band,
        urgency_score,urgency_reasons,date_parse_errors,is_ranked_output,raw_data
    from public.job_sync_stage incoming
    where incoming.sync_id=p_sync_id
      and not exists (
          select 1 from public.tracked_jobs existing
          where existing.source_key=incoming.source_key
      )
    on conflict(source_key) do nothing;
    get diagnostics v_inserted = row_count;

    -- Compare wide/material values once. Only rows with a real material change
    -- assign those columns; the following heartbeat update sees their refreshed
    -- last_seen_at and therefore touches only materially stable observations.
    update public.tracked_jobs tracked set
        company=incoming.company, source_scope=incoming.source_scope,
        title=incoming.title, location=incoming.location, department=incoming.department,
        apply_url=incoming.apply_url, source_url=incoming.source_url,
        source_platform=incoming.source_platform, primary_category=incoming.primary_category,
        matched_categories=incoming.matched_categories,
        relevance_score=incoming.relevance_score, relevance_band=incoming.relevance_band,
        positive_signals=incoming.positive_signals, negative_signals=incoming.negative_signals,
        location_status=incoming.location_status, source_updated_at=incoming.source_updated_at,
        source_posted_at=coalesce(incoming.source_posted_at,tracked.source_posted_at),
        source_closes_at=coalesce(incoming.source_closes_at,tracked.source_closes_at),
        last_seen_at=incoming.last_seen_at, is_ranked_output=incoming.is_ranked_output,
        raw_data=incoming.raw_data, date_parse_errors=incoming.date_parse_errors
    from public.job_sync_stage incoming
    where incoming.sync_id=p_sync_id
      and tracked.source_key=incoming.source_key
      and row(
            tracked.company, tracked.source_scope, tracked.title,
            tracked.location, tracked.department, tracked.apply_url,
            tracked.source_url, tracked.source_platform,
            tracked.primary_category, tracked.matched_categories,
            tracked.relevance_score, tracked.relevance_band,
            tracked.positive_signals, tracked.negative_signals,
            tracked.location_status, tracked.source_updated_at,
            tracked.source_posted_at, tracked.source_closes_at,
            tracked.is_ranked_output, tracked.raw_data, tracked.date_parse_errors
          ) is distinct from row(
            incoming.company, incoming.source_scope, incoming.title,
            incoming.location, incoming.department, incoming.apply_url,
            incoming.source_url, incoming.source_platform,
            incoming.primary_category, incoming.matched_categories,
            incoming.relevance_score, incoming.relevance_band,
            incoming.positive_signals, incoming.negative_signals,
            incoming.location_status, incoming.source_updated_at,
            coalesce(incoming.source_posted_at,tracked.source_posted_at),
            coalesce(incoming.source_closes_at,tracked.source_closes_at),
            incoming.is_ranked_output, incoming.raw_data, incoming.date_parse_errors
          );
    get diagnostics v_updated = row_count;

    -- last_seen_at participates in tracked_jobs_retention_removed_idx, so this
    -- is not generally a HOT update. It still avoids assigning wide JSONB and
    -- other unchanged material values. Although the comparison may detoast
    -- JSONB, the measured production gain must come from the controlled rollout,
    -- not from an inferred HOT benefit.
    update public.tracked_jobs tracked set
        last_seen_at=incoming.last_seen_at
    from public.job_sync_stage incoming
    where incoming.sync_id=p_sync_id
      and tracked.source_key=incoming.source_key
      and tracked.last_seen_at is distinct from incoming.last_seen_at;
    get diagnostics v_heartbeat = row_count;

    update public.tracked_job_source_scopes owner set
        provider_source_key=incoming.provider_source_key,
        last_seen_at=incoming.last_seen_at,
        missing_successful_runs=0,
        lifecycle_status=incoming.lifecycle_status,
        removed_at=incoming.removed_at
    from public.job_sync_stage incoming
    where incoming.sync_id=p_sync_id
      and owner.source_key=incoming.source_key
      and owner.source_scope_key=incoming.source_scope_key
      and row(
            owner.provider_source_key,
            owner.missing_successful_runs,
            owner.lifecycle_status,
            owner.removed_at
          ) is distinct from row(
            incoming.provider_source_key,
            0,
            incoming.lifecycle_status,
            incoming.removed_at
          );

    update public.tracked_job_source_scopes owner set
        last_seen_at=incoming.last_seen_at
    from public.job_sync_stage incoming
    where incoming.sync_id=p_sync_id
      and owner.source_key=incoming.source_key
      and owner.source_scope_key=incoming.source_scope_key
      and owner.last_seen_at is distinct from incoming.last_seen_at;

    insert into public.tracked_job_source_scopes (
        ownership_key,source_key,canonical_company,source_scope,source_scope_key,
        provider_source_key,first_seen_at,last_seen_at,missing_successful_runs,
        lifecycle_status,removed_at
    ) select encode(digest(source_key || E'\x1f' || source_scope_key,'sha256'),'hex'),
        source_key,company,source_scope,source_scope_key,provider_source_key,
        first_seen_at,last_seen_at,missing_successful_runs,lifecycle_status,removed_at
    from public.job_sync_stage incoming
    where incoming.sync_id=p_sync_id
      and not exists (
          select 1
          from public.tracked_job_source_scopes existing
          where existing.source_key=incoming.source_key
            and existing.source_scope_key=incoming.source_scope_key
      )
    on conflict(source_key,source_scope_key) do update set
        provider_source_key=excluded.provider_source_key,
        last_seen_at=excluded.last_seen_at, missing_successful_runs=0,
        lifecycle_status=excluded.lifecycle_status, removed_at=excluded.removed_at;

    -- Reconcile only canonical keys observed by this sync. This bounded guard
    -- repairs pre-existing drift for touched jobs without scanning the entire
    -- canonical table, and the DISTINCT predicate prevents no-op writes.
    with affected as (
        select incoming.source_key
        from public.job_sync_stage incoming
        where incoming.sync_id=p_sync_id
    ), aggregate as (
        select owner.source_key,
            bool_or(owner.lifecycle_status='active') as has_active,
            bool_or(owner.lifecycle_status='possibly_missing') as has_possible,
            min(owner.missing_successful_runs) as minimum_missing
        from affected
        join public.tracked_job_source_scopes owner using(source_key)
        group by owner.source_key
    ), canonical_updates as (
        update public.tracked_jobs tracked set
            status=case when aggregate.has_active or aggregate.has_possible
                        then 'active' else 'closed' end,
            lifecycle_status=case when aggregate.has_active then 'active'
                        when aggregate.has_possible then 'possibly_missing' else 'removed' end,
            missing_successful_runs=aggregate.minimum_missing,
            removed_at=case when aggregate.has_active or aggregate.has_possible then null
                            else coalesce(tracked.removed_at,v_session.seen_at) end
        from aggregate
        where tracked.source_key=aggregate.source_key
          and row(
                tracked.status,
                tracked.lifecycle_status,
                tracked.missing_successful_runs,
                tracked.removed_at
              ) is distinct from row(
                case when aggregate.has_active or aggregate.has_possible
                     then 'active' else 'closed' end,
                case when aggregate.has_active then 'active'
                     when aggregate.has_possible then 'possibly_missing' else 'removed' end,
                aggregate.minimum_missing,
                case when aggregate.has_active or aggregate.has_possible then null
                     else coalesce(tracked.removed_at,v_session.seen_at) end
              )
        returning tracked.source_key
    )
    select count(*) into v_canonical_updated from canonical_updates;

    with missing as (
        update public.tracked_job_source_scopes owner set
            missing_successful_runs=owner.missing_successful_runs+1,
            lifecycle_status=case when owner.missing_successful_runs+1 >= v_session.close_after_missing_runs
                then 'removed' else 'possibly_missing' end,
            removed_at=case when owner.missing_successful_runs+1 >= v_session.close_after_missing_runs
                then coalesce(owner.removed_at,v_session.seen_at) else owner.removed_at end
        where v_session.reconcile_absence
          and owner.source_scope_key=v_session.source_scope_key
          and owner.lifecycle_status<>'removed'
          and not(owner.provider_source_key=any(v_session.protected_source_keys))
          and not exists(select 1 from public.job_sync_stage incoming
              where incoming.sync_id=p_sync_id and incoming.source_key=owner.source_key)
        returning owner.ownership_key,owner.source_key,
                  owner.missing_successful_runs,owner.lifecycle_status,owner.removed_at
    ), affected as (
        select distinct missing.source_key from missing
    ), aggregate as (
        select owner.source_key,
            bool_or((case when missing.ownership_key is not null
                then missing.lifecycle_status else owner.lifecycle_status end)='active')
                as has_active,
            bool_or((case when missing.ownership_key is not null
                then missing.lifecycle_status else owner.lifecycle_status end)='possibly_missing')
                as has_possible,
            min(case when missing.ownership_key is not null
                then missing.missing_successful_runs
                else owner.missing_successful_runs end) as minimum_missing
        from affected
        join public.tracked_job_source_scopes owner using(source_key)
        left join missing using(ownership_key)
        group by owner.source_key
    ), canonical_updates as (
        update public.tracked_jobs tracked set
            status=case when aggregate.has_active then 'active'
                        when aggregate.has_possible then 'active' else 'closed' end,
            lifecycle_status=case when aggregate.has_active then 'active'
                        when aggregate.has_possible then 'possibly_missing' else 'removed' end,
            missing_successful_runs=aggregate.minimum_missing,
            removed_at=case when aggregate.has_active or aggregate.has_possible then null
                            else coalesce(tracked.removed_at,v_session.seen_at) end
        from aggregate
        where tracked.source_key=aggregate.source_key
          and row(
                tracked.status,
                tracked.lifecycle_status,
                tracked.missing_successful_runs,
                tracked.removed_at
              ) is distinct from row(
                case when aggregate.has_active then 'active'
                     when aggregate.has_possible then 'active' else 'closed' end,
                case when aggregate.has_active then 'active'
                     when aggregate.has_possible then 'possibly_missing' else 'removed' end,
                aggregate.minimum_missing,
                case when aggregate.has_active or aggregate.has_possible then null
                     else coalesce(tracked.removed_at,v_session.seen_at) end
              )
        returning tracked.source_key
    )
    select (select count(*) from missing),
           v_canonical_updated+(select count(*) from canonical_updates)
      into v_missing_incremented,v_canonical_updated;

    select count(*) into v_closed from public.tracked_jobs tracked
    where tracked.status='closed' and tracked.source_key in (
        select source_key from public.tracked_job_source_scopes
        where source_scope_key=v_session.source_scope_key
    );
    v_result:=jsonb_build_object('inserted',v_inserted,'updated',v_updated,
        'unchanged',v_stage_rows-v_inserted-v_updated,'heartbeat_writes',v_heartbeat,
        'missing_incremented',v_missing_incremented,
        'closed',v_closed,'replayed',false);
    insert into public.scan_source_syncs(scan_id,company,source_scope,result)
    values(v_session.scan_id,v_session.company,v_session.source_scope,v_result);
    update public.job_sync_sessions set status='finalized',result=v_result,
        finalized_at=now(),updated_at=now() where sync_id=p_sync_id;
    delete from public.job_sync_chunks where sync_id=p_sync_id;
    delete from public.job_sync_stage where sync_id=p_sync_id;
    return v_result;
end;
$$;

revoke all on function public.finalize_student_job_source_sync(uuid)
    from public, anon, authenticated;
grant execute on function public.finalize_student_job_source_sync(uuid) to service_role;
comment on function public.finalize_student_job_source_sync(uuid) is
    'Finalizes one source atomically. Updated counts material job changes, while unchanged includes last_seen_at-only observations.';

commit;
