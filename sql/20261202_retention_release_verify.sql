\set ON_ERROR_STOP on
\if :{?release_phase}
\else
\set release_phase installed
\endif
begin read only;
select set_config('ping.retention_verify_phase', :'release_phase', true) <> '' as phase_set \gset

-- Verify the installed contract before allowing application writers to resume.
do $verify$
declare
    expected record;
    installed pg_proc%rowtype;
    phase text := current_setting('ping.retention_verify_phase');
begin
    if phase not in ('before', 'installed', 'rollback') then
        raise exception 'Unknown retention verification phase: %', phase;
    end if;
    for expected in select * from (values
        ('public.job_retention_age_timestamp(text,text,text,timestamptz,jsonb)', 'bef753d63d96ae753940e9949f141372', false, 'search_path=public, pg_temp', 'installed'),
        ('public.job_retention_age_timestamp(text,text,text,timestamptz,jsonb)', 'bef753d63d96ae753940e9949f141372', false, 'search_path=public, pg_temp', 'rollback'),
        ('public.maintain_student_job_retention(boolean,timestamptz,integer,boolean,integer,integer,integer)', '20219b7381d36186559ba684cd4fc8ae', true, 'search_path=public, pg_temp', 'installed'),
        ('public.maintain_student_job_retention(boolean,timestamptz,integer,boolean,integer,integer,integer)', '20219b7381d36186559ba684cd4fc8ae', true, 'search_path=public, pg_temp', 'rollback'),
        ('public.maintain_student_job_retention(boolean,timestamptz,integer,boolean,integer,integer,integer)', '2a64b09482ad7e3ae319ee2d45e3f9d9', true, 'search_path=public, pg_temp', 'before'),
        ('public.finalize_student_job_source_sync(uuid)', '59fb5490097147419fc1b91f5884b844', true, 'search_path=public, extensions, pg_temp', 'installed'),
        ('public.finalize_student_job_source_sync(uuid)', '074278338ef792e76e665f9c1eb9e758', true, 'search_path=public, extensions, pg_temp', 'before'),
        ('public.finalize_student_job_source_sync(uuid)', '074278338ef792e76e665f9c1eb9e758', true, 'search_path=public, extensions, pg_temp', 'rollback'),
        ('public.stage_student_job_source_chunk(uuid,integer,integer,bigint,text,jsonb)', '87255948c05b90a2484aff415b0bad0b', true, 'search_path=public, pg_temp', 'all')
    ) checks(signature, body_hash, security_definer, search_path, phase_group)
    where phase_group in (phase, 'all')
    loop
        select * into installed from pg_catalog.pg_proc
        where oid = to_regprocedure(expected.signature);
        if not found
           or installed.proowner <> 'postgres'::regrole
           or md5(replace(installed.prosrc, E'\r\n', E'\n')) <> expected.body_hash
           or installed.prosecdef is distinct from expected.security_definer
           or installed.proconfig is distinct from array[expected.search_path]
           or not has_function_privilege('service_role', installed.oid, 'EXECUTE')
           or has_function_privilege('anon', installed.oid, 'EXECUTE')
           or has_function_privilege('authenticated', installed.oid, 'EXECUTE')
           or exists (
               select 1 from aclexplode(coalesce(installed.proacl, acldefault('f', installed.proowner))) acl
               where acl.grantee not in (installed.proowner, 'service_role'::regrole)
                  or (acl.grantee = 'service_role'::regrole
                      and (acl.is_grantable or acl.grantor <> installed.proowner))
           ) then
            raise exception 'Unexpected definition, owner, or permissions for %', expected.signature;
        end if;
    end loop;
    if exists (select 1 from public.job_sync_sessions where status = 'staging') then
        raise exception 'Retention release requires zero open staging sessions';
    end if;
end;
$verify$;

select case current_setting('ping.retention_verify_phase')
           when 'before' then 'PASS_RETENTION_BEFORE'
           when 'rollback' then 'PASS_RETENTION_ROLLBACK'
           else 'PASS_GUARDED_RETENTION'
       end as status,
       count(*) filter (where status = 'staging') as open_staging_sessions
from public.job_sync_sessions;
commit;
