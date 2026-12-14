-- Let Postgres build the caller's membership set once per query instead of
-- invoking is_room_member for every candidate and vote. room_members itself
-- still uses its original non-recursive RLS helper. No new grants.
alter policy candidates_select on public.room_candidates using (
  room_id in (select m.room_id from public.room_members m where m.user_id = (select auth.uid()))
);
alter policy votes_select on public.votes using (
  room_id in (select m.room_id from public.room_members m where m.user_id = (select auth.uid()))
);

-- Both branches remain caller-bound. Keep the explicit room check in addition
-- to candidate RLS, and the history path after the last member leaves (0022).
alter policy restaurants_select on public.restaurants using (
  exists (
    select 1 from public.room_candidates rc
    where rc.restaurant_id = restaurants.id
      and rc.room_id in (select m.room_id from public.room_members m where m.user_id = (select auth.uid()))
  ) or exists (
    select 1 from public.dining_history h
    where h.restaurant_id = restaurants.id and h.user_id = (select auth.uid())
  )
);
