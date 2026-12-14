-- One statement, one MVCC snapshot. Use the caller's RLS policies and column grants.
-- In particular, never serialize rooms.* (private center coordinates) or profiles.*.
create function public.room_snapshot(p_room_id uuid)
returns jsonb language sql stable security invoker set search_path = '' as $$
  select jsonb_build_object(
    'room', to_jsonb(r),
    'members', coalesce((
      select jsonb_agg(to_jsonb(m) order by m.joined_at, m.user_id)
      from (
        select rm.room_id, rm.user_id, rm.joined_at, rm.budget_max, rm.cuisines, rm.dietary,
               rm.max_distance_m, rm.transport, rm.rating_pref, rm.ready,
               jsonb_build_object('display_name', p.display_name) as profiles
        from public.room_members rm left join public.profiles p on p.id = rm.user_id
        where rm.room_id = r.id
      ) m
    ), '[]'::jsonb)
  ) || case when r.status = 'lobby' then
    -- Skip all six detail queries on every lobby poll. A phase change automatically
    -- selects the full bundle, even if the caller still thinks it is in the lobby.
    '{"candidates":[],"draw":null,"votes":[],"locationVotes":[],"shortlistVotes":[],"shortlistPicks":[]}'::jsonb
  else jsonb_build_object(
    'candidates', coalesce((
      select jsonb_agg(to_jsonb(c) order by c.restaurant_id)
      from (
        select rc.room_id, rc.restaurant_id, rc.status, rc.probability, rc.weight_breakdown,
               rc.exclusion_reason, rc.exclusion_kinds,
               jsonb_build_object('name', s.name, 'address', s.address, 'lat', s.lat, 'lng', s.lng,
                 'place_id', s.place_id, 'source', s.source, 'rating', s.rating,
                 'price_level', s.price_level, 'cuisine_tags', s.cuisine_tags,
                 'wheelchair_entrance', s.wheelchair_entrance) as restaurants
        from public.room_candidates rc join public.restaurants s on s.id = rc.restaurant_id
        where rc.room_id = r.id
      ) c
    ), '[]'::jsonb),
    'draw', (select jsonb_build_object('room_id', d.room_id, 'winner_restaurant_id', d.winner_restaurant_id,
               'seed', d.seed, 'probabilities', d.probabilities, 'version', d.version)
             from public.draws d where d.room_id = r.id order by d.version desc limit 1),
    'votes', coalesce((select jsonb_agg(jsonb_build_object('room_id', v.room_id, 'user_id', v.user_id,
              'restaurant_id', v.restaurant_id, 'kind', v.kind) order by v.created_at)
              from public.votes v where v.room_id = r.id), '[]'::jsonb),
    'locationVotes', coalesce((select jsonb_agg(jsonb_build_object('room_id', v.room_id, 'user_id', v.user_id))
              from public.location_change_votes v where v.room_id = r.id), '[]'::jsonb),
    'shortlistVotes', coalesce((select jsonb_agg(jsonb_build_object('room_id', v.room_id, 'user_id', v.user_id))
              from public.shortlist_votes v where v.room_id = r.id), '[]'::jsonb),
    'shortlistPicks', coalesce((select jsonb_agg(jsonb_build_object('room_id', p.room_id,
              'user_id', p.user_id, 'restaurant_id', p.restaurant_id))
              from public.shortlist_picks p where p.room_id = r.id), '[]'::jsonb)
  ) end
  from (
    select id, code, host_id, status, exploration, meal_time, cuisine_filter, accessibility_mode,
           draw_version, search_version, has_location
    from public.rooms where id = p_room_id
  ) r
$$;
revoke all on function public.room_snapshot(uuid) from public, anon;
grant execute on function public.room_snapshot(uuid) to authenticated;

-- restaurants_select checks whether a restaurant occurs in any accessible room.
create index room_candidates_by_restaurant on public.room_candidates (restaurant_id, room_id);

-- Bound the Google fallback scan before exact great-circle filtering in Go.
create index restaurants_google_coordinates on public.restaurants (lat, lng) where source = 'google';
