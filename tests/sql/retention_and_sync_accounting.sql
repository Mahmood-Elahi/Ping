-- Run with psql -v ON_ERROR_STOP=1 from a disposable database with the latest migrations.
begin;

do $$
begin
    if current_database() <> 'ping_retention_test' or inet_server_addr() is not null then
        raise exception 'these fixtures require the local ping_retention_test database';
    end if;
    if exists (select from public.tracked_jobs) then
        raise exception 'these fixtures require an empty test database';
    end if;
end;
$$;

-- Posting timestamps and discovery dates sampled from run #439. Source keys
-- use a test namespace. The extra legacy row represents absent provenance.
insert into public.tracked_jobs (
    source_key, company, title, source_platform, source_posted_at, first_seen_at, raw_data
)
select source_key, company, 'Retention fixture', 'lever', posted, discovered, basis::jsonb
from (values
    ('zoox', 'Zoox', '2026-10-02T20:29:21.193000Z', '2026-10-20T05:00:26.798136Z'::timestamptz, '{"posting_date_basis":"unverified"}'),
    ('aeva', 'Aeva Technologies', '2026-09-30T00:12:30.230000Z', '2026-10-07T23:03:49.428814Z', '{"posting_date_basis":"unverified"}'),
    ('magnet', 'Magnet Forensics', '2026-09-18T16:11:09.102000Z', '2026-10-06T22:39:11.98549Z', '{"posting_date_basis":"unverified"}'),
    ('spotify', 'Spotify', '2026-10-01T11:42:05.650000Z', '2026-10-06T13:20:41.253369Z', '{"posting_date_basis":"unverified"}'),
    ('caseware', 'Caseware', '2026-10-02T18:57:02.551000Z', '2026-10-05T14:31:23.56036Z', '{"posting_date_basis":"unverified"}'),
    ('legacy', 'Legacy Lever', '2026-08-01', '2026-08-02', '{}')
) fixture(source_key,company,posted,discovered,basis);

insert into public.tracked_jobs (
    source_key, company, title, source_platform, source_posted_at, first_seen_at,
    raw_data, freshness_band, date_parse_errors
)
select source_key, 'Retention Fixture', 'Retention fixture', 'greenhouse', posted,
       discovered, basis::jsonb, cached, errors::jsonb
from (values
    ('a-corrected', '2026-09-17', '2026-10-23'::timestamptz, '{"posting_date_basis":"absolute"}', 'fresh', '[]'),
    ('b-discovery', null, '2026-08-25', '{}', 'fresh', '[]'),
    ('c-old', '2026-08-05', '2026-09-07', '{}', 'new', '[]'),
    ('boundary', '2026-10-03T04:23:32.298992Z', '2026-10-03', '{}', 'fresh', '[]'),
    ('future', '2027-01-01', '2026-08-25', '{}', 'fresh', '[]'),
    ('invalid', '2026-09-01T24:00Z', '2026-08-25', '{}', 'fresh', '[]'),
    ('date-error', null, '2026-08-25', '{}', 'fresh', '[{"field":"source_posted_at","reason":"unparseable"}]'),
    ('cached-stale', '2026-11-30', '2026-11-30', '{}', 'stale', '[]'),
    ('linked', '2026-08-04', '2026-08-25', '{}', 'fresh', '[]')
) fixture(source_key,posted,discovered,basis,cached,errors);

insert into public.applications (job_id,application_status)
select id,'applied' from public.tracked_jobs where source_key='linked';

insert into public.tracked_jobs (
    source_key, company, title, source_platform, source_posted_at,
    lifecycle_status,status,removed_at,missing_successful_runs
)
select 'closed-' || n, 'Retention Fixture', 'Retention fixture', 'greenhouse',
       '2026-08-15', 'removed', 'closed', '2026-12-01', 2
from generate_series(1,3) n;

insert into public.tracked_job_source_scopes (
    ownership_key,source_key,canonical_company,source_scope_key,provider_source_key
)
select source_key || ':fixture', source_key,company,lower(company) || '::default',source_key
from public.tracked_jobs;

set session authorization service_role;
do $$
declare
    ref timestamptz := '2026-12-02T04:23:32.298992Z';
    plan jsonb;
begin
    -- The legacy scheduled client still calls p_execute=true.
    begin
        perform public.maintain_student_job_retention(true,ref,60,false,0,7,1);
        raise exception 'legacy service-role cleanup unexpectedly succeeded';
    exception when insufficient_privilege then
        null;
    end;
    plan := public.maintain_student_job_retention(false,ref,60,false,0,7,1);
    perform set_config('ping.retention_reviewed_plan', plan::text, true);
    begin
        perform public.maintain_student_job_retention(true,ref,60,false,0,7,1);
        raise exception 'service-role cleanup with a plan unexpectedly succeeded';
    exception when insufficient_privilege then
        null;
    end;
    perform set_config('ping.retention_reviewed_plan', '', true);
end;
$$;
reset session authorization;
drop table pg_temp.job_retention_candidates,pg_temp.sync_retention_candidates;

do $$
declare
    ref timestamptz := '2026-12-02T04:23:32.298992Z';
    plan jsonb;
    result jsonb;
begin
    plan := public.maintain_student_job_retention(false,ref,60,true,0,7,1);
    if (plan#>>'{before,over_60_days}')::int <> 3
       or (plan#>>'{before,removed_closed}')::int <> 3
       or (plan#>>'{before,protected_by_application}')::int <> 1
       or (plan#>>'{before,untrusted_old_posting_dates}')::int < 6
       or (plan#>>'{deleted,tracked_jobs}')::int <> 0 then
        raise exception 'retention dry-run misclassified fixtures: %', plan;
    end if;
    drop table pg_temp.job_retention_candidates,pg_temp.sync_retention_candidates;

    begin
        perform public.maintain_student_job_retention(true,ref,60,true,0,7,1);
        raise exception 'unreviewed postgres cleanup unexpectedly succeeded';
    exception when insufficient_privilege then
        null;
    end;
    perform set_config('ping.retention_reviewed_plan', plan::text, true);
    begin
        perform public.maintain_student_job_retention(true,ref,60,true,0,7,2);
        raise exception 'mismatched review unexpectedly succeeded';
    exception when raise_exception then
        if sqlerrm <> 'retention plan changed; review a fresh dry run' then
            raise;
        end if;
    end;
    result := public.maintain_student_job_retention(true,ref,60,true,0,7,1);
    if (result#>>'{before,over_60_days}')::int <> 1
       or (result#>>'{before,removed_closed}')::int <> 1
       or (result#>>'{deleted,tracked_jobs}')::int <> 2
       or (result#>>'{deleted,tracked_job_source_scope_rows}')::int <> 2
       or current_setting('ping.retention_reviewed_plan', true) <> ''
       or exists (select from public.tracked_jobs where source_key in ('a-corrected','closed-1')) then
        raise exception 'retention budgets failed to make independent progress: %', result;
    end if;
    drop table pg_temp.job_retention_candidates,pg_temp.sync_retention_candidates;

    plan := public.maintain_student_job_retention(false,ref,60,true,0,7,3);
    drop table pg_temp.job_retention_candidates,pg_temp.sync_retention_candidates;
    perform set_config('ping.retention_reviewed_plan', plan::text, true);
    result := public.maintain_student_job_retention(true,ref,60,true,0,7,3);
    if (result#>>'{deleted,tracked_jobs}')::int <> 4
       or exists (
          select from public.tracked_jobs
          where source_key in ('b-discovery','c-old','closed-2','closed-3')
       )
       or (select count(*) from public.tracked_jobs) <> 12 then
        raise exception 'retention deleted protected rows or missed eligible rows: %', result;
    end if;
end;
$$;

create function pg_temp.sync_fixture(observed timestamptz, absence boolean, jobs jsonb)
returns jsonb language plpgsql as $$
declare
    session_id uuid := gen_random_uuid();
    n integer := jsonb_array_length(jobs);
    bytes integer := case when n > 0 then octet_length(jobs::text) else 0 end;
    result jsonb;
begin
    perform public.begin_student_job_source_sync(
        session_id,gen_random_uuid(),'Sync Fixture','default','sync fixture::default',
        least(n,1),n,bytes,absence,'{}',2,observed,null
    );
    if n > 0 then
        perform public.stage_student_job_source_chunk(session_id,0,n,bytes,md5(jobs::text),jobs);
    end if;
    result := public.finalize_student_job_source_sync(session_id);
    if (public.finalize_student_job_source_sync(session_id)->>'replayed')::boolean is distinct from true
       or exists (select from public.job_sync_stage where sync_id=session_id) then
        raise exception 'finalization did not commit cleanup and retry atomically';
    end if;
    return result;
end;
$$;

do $$
declare
    first_seen timestamptz := '2026-12-01T04:23:32Z';
    second_seen timestamptz := first_seen + interval '4 hours';
    third_seen timestamptz := second_seen + interval '4 hours';
    job jsonb := jsonb_build_object(
        'source_key','sync-unchanged','provider_source_key','sync-unchanged',
        'company','Sync Fixture','source_scope','default','source_scope_key','sync fixture::default',
        'title','Placement Student','source_platform','greenhouse','relevance_score',70,
        'first_seen_at',first_seen,'last_seen_at',first_seen,'status','active',
        'lifecycle_status','active','missing_successful_runs',0,'urgency_score',50,
        'is_ranked_output',true,'source_posted_at','2026-11-30'
    );
    result jsonb;
begin
    result := pg_temp.sync_fixture(first_seen,true,jsonb_build_array(job || jsonb_build_object(
        'raw_data','{}'::jsonb,'date_parse_errors','[]'::jsonb,'location',null
    )));
    if (result->>'inserted')::int <> 1 or (result->>'updated')::int <> 0 then
        raise exception 'sparse payload failed insertion: %', result;
    end if;

    job := job || jsonb_build_object('last_seen_at',second_seen);
    result := pg_temp.sync_fixture(second_seen,true,jsonb_build_array(job));
    if (result->>'unchanged')::int <> 1 or (result->>'heartbeat_writes')::int <> 1
       or (result->>'updated')::int <> 0
       or not exists (
           select from public.tracked_jobs j join public.tracked_job_source_scopes owner using(source_key)
           where j.source_key='sync-unchanged'
             and j.first_seen_at=first_seen and owner.first_seen_at=first_seen
             and j.last_seen_at=second_seen and owner.last_seen_at=second_seen
             and j.raw_data='{}' and j.date_parse_errors='[]'
       ) then
        raise exception 'heartbeat changed material data or lost last_seen: %', result;
    end if;

    job := job || jsonb_build_object(
        'last_seen_at',third_seen,'source_posted_at','2026-09-17',
        'raw_data','{"posting_date_basis":"absolute"}'::jsonb,
        'date_parse_errors','["source_closes_at:unparseable"]'::jsonb
    );
    result := pg_temp.sync_fixture(third_seen,true,jsonb_build_array(job));
    if (result->>'updated')::int <> 1 or (result->>'heartbeat_writes')::int <> 0
       or not exists (
           select from public.tracked_jobs
           where source_key='sync-unchanged' and first_seen_at=first_seen and last_seen_at=third_seen
             and source_posted_at='2026-09-17' and raw_data->>'posting_date_basis'='absolute'
             and date_parse_errors='["source_closes_at:unparseable"]'
       ) then
        raise exception 'date correction failed or changed discovery history: %', result;
    end if;

    perform pg_temp.sync_fixture(third_seen + interval '1 hour',false,'[]');
    perform pg_temp.sync_fixture(third_seen + interval '2 hours',true,'[]');
    if not exists (select from public.tracked_jobs where source_key='sync-unchanged'
                   and lifecycle_status='possibly_missing' and missing_successful_runs=1) then
        raise exception 'non-authoritative or first authoritative absence closed the job';
    end if;
    perform pg_temp.sync_fixture(third_seen + interval '3 hours',true,'[]');
    if not exists (select from public.tracked_jobs where source_key='sync-unchanged'
                   and lifecycle_status='removed' and missing_successful_runs=2) then
        raise exception 'second authoritative absence did not close the job';
    end if;
end;
$$;

rollback;
