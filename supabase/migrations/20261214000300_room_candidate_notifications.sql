-- Web reads candidates via room_snapshot and subscribes to rooms, never to
-- individual candidate rows. One vote can change every normalized probability.
-- Keep the existing room_candidates_signal_delete trigger and the rooms update
-- from updateScoresSQL so subscribers still refresh when only scores change.
do $$
begin
  if exists (
    select 1 from pg_catalog.pg_publication_tables
    where pubname = 'supabase_realtime' and schemaname = 'public' and tablename = 'room_candidates'
  ) then
    alter publication supabase_realtime drop table public.room_candidates;
  end if;
end $$;
