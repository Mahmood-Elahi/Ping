\set ON_ERROR_STOP on
-- Execute exactly one reviewed batch on a direct PostgreSQL admin connection.
begin;
set local lock_timeout = '5s';
set local statement_timeout = '120s';
select set_config('ping.retention_reviewed_plan', :'reviewed_plan', true) <> '' as plan_loaded \gset
with plan as (select :'reviewed_plan'::jsonb as report)
select jsonb_pretty(public.maintain_student_job_retention(
    true,
    (report #>> '{policy,as_of_utc}')::timestamp at time zone 'UTC',
    60, false, 0, 7, (report ->> 'batch_size')::integer
))
from plan;
commit;
