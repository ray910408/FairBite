-- 沿用投票的私人刷新訊號。模式由房主透過 PostgREST 寫入，初選由 Go 寫入，
-- 一律到交易提交才通知。每次只取當下仍在房內的成員，不附帶設定或選票。
create function public.signal_room_controls()
returns trigger language plpgsql security definer set search_path = '' as $$
declare
  ids uuid[];
begin
  if tg_table_name = 'rooms' then
    ids := array[new.id];
  else
    -- 取消初選會一次刪除多筆圈選。依房間通知，避免每張票都推送給整房。
    ids := array(select distinct room_id from changed);
  end if;

  perform realtime.send('{}'::jsonb, 'refresh',
    'vote:' || m.user_id::text || ':' || m.room_id::text, true)
    from public.room_members m where m.room_id = any(ids);
  return null;
end
$$;
revoke execute on function public.signal_room_controls() from public, anon, authenticated, service_role;

create trigger room_mode_refresh
after update of exploration, accessibility_mode, cuisine_filter, meal_time on public.rooms
for each row when (
  new.status = 'lobby' and
  (old.exploration, old.accessibility_mode, old.cuisine_filter, old.meal_time)
    is distinct from (new.exploration, new.accessibility_mode, new.cuisine_filter, new.meal_time)
) execute function public.signal_room_controls();

create trigger shortlist_vote_added after insert on public.shortlist_votes
  referencing new table as changed for each statement execute function public.signal_room_controls();
create trigger shortlist_vote_removed after delete on public.shortlist_votes
  referencing old table as changed for each statement execute function public.signal_room_controls();
create trigger shortlist_pick_added after insert on public.shortlist_picks
  referencing new table as changed for each statement execute function public.signal_room_controls();
create trigger shortlist_pick_removed after delete on public.shortlist_picks
  referencing old table as changed for each statement execute function public.signal_room_controls();
