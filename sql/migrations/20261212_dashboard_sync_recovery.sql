\set ON_ERROR_STOP on
begin;
set local lock_timeout = '5s';

create table public.dashboard_sync_recovery (
    scan_id uuid primary key,
    status text not null default 'uploading'
        check (status in ('uploading', 'pending', 'complete')),
    format_version integer not null check (format_version > 0),
    payload_sha256 text not null check (payload_sha256 ~ '^[0-9a-f]{64}$'),
    chunk_count integer not null check (chunk_count between 1 and 256),
    original_workflow_run text not null check (original_workflow_run ~ '^[0-9]{1,20}$'),
    created_at timestamptz not null default clock_timestamp(),
    completed_at timestamptz,
    writer_token uuid,
    lease_until timestamptz,
    check ((writer_token is null) = (lease_until is null)),
    check ((status = 'complete') = (completed_at is not null)),
    check (status <> 'complete' or writer_token is null)
);
create unique index dashboard_sync_recovery_one_active
    on public.dashboard_sync_recovery ((true)) where status <> 'complete';

create table public.dashboard_sync_recovery_chunks (
    scan_id uuid not null references public.dashboard_sync_recovery(scan_id) on delete cascade,
    chunk_number integer not null check (chunk_number between 0 and 255),
    payload text not null check (octet_length(payload) between 4 and 349528),
    primary key (scan_id, chunk_number)
);

alter table public.dashboard_sync_recovery enable row level security;
alter table public.dashboard_sync_recovery_chunks enable row level security;
revoke all on public.dashboard_sync_recovery, public.dashboard_sync_recovery_chunks
    from public, anon, authenticated, service_role;
grant select, insert, update on public.dashboard_sync_recovery to service_role;
grant select, insert on public.dashboard_sync_recovery_chunks to service_role;

create function public.purge_completed_dashboard_sync_payload() returns trigger
language plpgsql security definer set search_path = pg_catalog, pg_temp
as $$
begin
    delete from public.dashboard_sync_recovery_chunks where scan_id = new.scan_id;
    return new;
end;
$$;
revoke all on function public.purge_completed_dashboard_sync_payload()
    from public, anon, authenticated, service_role;

create trigger purge_completed_dashboard_sync_payload
    after update of status on public.dashboard_sync_recovery
    for each row when (old.status = 'pending' and new.status = 'complete')
    execute function public.purge_completed_dashboard_sync_payload();

notify pgrst, 'reload schema';
commit;
