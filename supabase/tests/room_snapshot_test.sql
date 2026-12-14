begin;
create extension if not exists pgtap with schema extensions;
select plan(19);
select ok(not has_function_privilege('anon','public.room_snapshot(uuid)','execute'), 'no anonymous RPC');
select ok(not (select prosecdef from pg_proc where oid='public.room_snapshot(uuid)'::regprocedure), 'runs under caller RLS');

insert into auth.users(id,email) values
 ('ba000000-0000-0000-0000-000000000001','snapshot-a@test.dev'),
 ('ba000000-0000-0000-0000-000000000002','snapshot-b@test.dev');
insert into public.rooms(id,host_id,center_lat,center_lng)
 values ('ba000000-0000-0000-0000-000000000010','ba000000-0000-0000-0000-000000000001',25,121);
insert into public.room_members(room_id,user_id)
 values ('ba000000-0000-0000-0000-000000000010','ba000000-0000-0000-0000-000000000001');
set local role authenticated;
set local "request.jwt.claims" = '{"sub":"ba000000-0000-0000-0000-000000000002","role":"authenticated"}';
select is(public.room_snapshot('ba000000-0000-0000-0000-000000000010'),null::jsonb,'outsider sees no bundle');
set local "request.jwt.claims" = '{"sub":"ba000000-0000-0000-0000-000000000001","role":"authenticated"}';
create temp table lobby as select public.room_snapshot('ba000000-0000-0000-0000-000000000010') as doc;
select is(doc#>>'{room,status}','lobby','member sees lobby') from lobby;
select ok(not ((doc->'room') ?| array['center_lat','center_lng','delete_version']), 'no private fields') from lobby;
select is(jsonb_array_length(doc->'members'),1,'members loaded') from lobby;
select is(doc#>'{members,0,profiles}', '{"display_name":"snapshot-a"}'::jsonb,'display name only') from lobby;
select is(doc - 'room' - 'members',
 '{"candidates":[],"draw":null,"votes":[],"locationVotes":[],"shortlistVotes":[],"shortlistPicks":[]}'::jsonb,
 'lobby clears all previous round details') from lobby;
reset role;
update public.rooms set status='voting' where id='ba000000-0000-0000-0000-000000000010';
insert into public.restaurants(id,place_id,name,lat,lng,source)
 values ('ba000000-0000-0000-0000-000000000020','snapshot-test','Example',25,121,'mock');
insert into public.room_candidates(room_id,restaurant_id,status,probability)
 values ('ba000000-0000-0000-0000-000000000010','ba000000-0000-0000-0000-000000000020','kept',1);
insert into public.votes(room_id,user_id,restaurant_id,kind)
 values ('ba000000-0000-0000-0000-000000000010','ba000000-0000-0000-0000-000000000001',
         'ba000000-0000-0000-0000-000000000020','up');
insert into public.draws(room_id,winner_restaurant_id,seed,probabilities,version)
 select 'ba000000-0000-0000-0000-000000000010','ba000000-0000-0000-0000-000000000020','seed','{}'::jsonb,i
 from generate_series(1,2) i;
set local role authenticated;
create temp table active_bundle as select public.room_snapshot('ba000000-0000-0000-0000-000000000010') as doc;
select is(doc#>>'{candidates,0,restaurants,name}','Example','embedded restaurant') from active_bundle;
select is(doc#>>'{votes,0,kind}','up','votes loaded') from active_bundle;
select is(doc#>>'{draw,version}','2','latest draw only') from active_bundle;
set local "request.jwt.claims" = '{"sub":"ba000000-0000-0000-0000-000000000002","role":"authenticated"}';
select is(public.room_snapshot('ba000000-0000-0000-0000-000000000010'),null::jsonb,'no details for nonmember');
select is((select count(*) from public.room_candidates where room_id='ba000000-0000-0000-0000-000000000010'),0::bigint,'no direct candidates for outsider');
select is((select count(*) from public.votes where room_id='ba000000-0000-0000-0000-000000000010'),0::bigint,'no direct votes for outsider');
select is((select count(*) from public.restaurants where place_id='snapshot-test'),0::bigint,'no restaurant via another room');
reset role;
insert into public.room_members(room_id,user_id)
 values ('ba000000-0000-0000-0000-000000000010','ba000000-0000-0000-0000-000000000002');
set local role authenticated;
select is((select count(*) from public.votes where room_id='ba000000-0000-0000-0000-000000000010'),1::bigint,'joined member sees votes');
select is((select count(*) from public.restaurants where place_id='snapshot-test'),1::bigint,'joined member sees restaurant');
reset role;
delete from public.room_members where user_id='ba000000-0000-0000-0000-000000000002';
set local role authenticated;
select is((select count(*) from public.restaurants where place_id='snapshot-test'),0::bigint,'leave immediately revokes room access');
reset role;
insert into public.dining_history(user_id,restaurant_id)
 values ('ba000000-0000-0000-0000-000000000002','ba000000-0000-0000-0000-000000000020');
set local role authenticated;
select is((select count(*) from public.restaurants where place_id='snapshot-test'),1::bigint,'own history independently permits access');
select * from finish();
rollback;
