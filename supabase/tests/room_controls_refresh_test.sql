begin;
create extension if not exists pgtap with schema extensions;
select plan(9);

insert into auth.users(id,email) values
  ('fb810000-0000-4000-8000-000000000001','controls-a@test.dev'),
  ('fb810000-0000-4000-8000-000000000002','controls-b@test.dev');
insert into public.rooms(id,host_id,center_lat,center_lng) values
  ('fb810000-0000-4000-8000-000000000010','fb810000-0000-4000-8000-000000000001',25,121);
insert into public.room_members(room_id,user_id) values
  ('fb810000-0000-4000-8000-000000000010','fb810000-0000-4000-8000-000000000001'),
  ('fb810000-0000-4000-8000-000000000010','fb810000-0000-4000-8000-000000000002');
create temp view sent as select * from realtime.messages
  where topic like 'vote:%:fb810000-0000-4000-8000-000000000010';

set local role authenticated;
set local "request.jwt.claims" = '{"sub":"fb810000-0000-4000-8000-000000000001","role":"authenticated"}';
update public.rooms set accessibility_mode = true where id = 'fb810000-0000-4000-8000-000000000010';
reset role;
select is((select count(distinct topic) from sent where private and event = 'refresh'), 2::bigint,
  'a host mode change notifies both recipients privately');
update public.rooms set accessibility_mode = true where id = 'fb810000-0000-4000-8000-000000000010';
select is((select count(*) from sent), 2::bigint, 'unchanged settings do not notify');
savepoint before_mode;
update public.rooms set cuisine_filter = true where id = 'fb810000-0000-4000-8000-000000000010';
rollback to before_mode;
select is((select count(*) from sent), 2::bigint, 'rollback discards pending notifications');

update public.rooms set status = 'candidates' where id = 'fb810000-0000-4000-8000-000000000010';
insert into public.shortlist_votes(room_id,user_id) values
  ('fb810000-0000-4000-8000-000000000010','fb810000-0000-4000-8000-000000000001');
select is((select count(*) from sent), 4::bigint, 'shortlist vote notifies');
delete from public.shortlist_votes where room_id = 'fb810000-0000-4000-8000-000000000010';
select is((select count(*) from sent), 6::bigint, 'shortlist withdrawal notifies');

update public.rooms set status = 'shortlisting' where id = 'fb810000-0000-4000-8000-000000000010';
insert into public.restaurants(id,place_id,name,lat,lng,source) values
  ('fb810000-0000-4000-8000-000000000020','controls-a','A',25,121,'mock'),
  ('fb810000-0000-4000-8000-000000000021','controls-b','B',25,121,'mock');
insert into public.room_candidates(room_id,restaurant_id,status,probability) values
  ('fb810000-0000-4000-8000-000000000010','fb810000-0000-4000-8000-000000000020','kept',0.5),
  ('fb810000-0000-4000-8000-000000000010','fb810000-0000-4000-8000-000000000021','kept',0.5);
insert into public.shortlist_picks(room_id,user_id,restaurant_id)
  select room_id,'fb810000-0000-4000-8000-000000000001',restaurant_id
  from public.room_candidates where room_id = 'fb810000-0000-4000-8000-000000000010';
select is((select count(*) from sent), 8::bigint, 'multi-row pick sends once per member');
delete from public.shortlist_picks where room_id = 'fb810000-0000-4000-8000-000000000010';
select is((select count(*) from sent), 10::bigint, 'multi-row withdrawal sends once per member');
delete from public.room_members where user_id = 'fb810000-0000-4000-8000-000000000002';
update public.rooms set status = 'lobby', cuisine_filter = true where id = 'fb810000-0000-4000-8000-000000000010';
select is((select count(*) from sent), 11::bigint, 'only one member remains');
select is((select count(*) from sent where topic like 'vote:fb810000-0000-4000-8000-000000000002:%'),
  5::bigint, 'departed member receives no further notification');
select * from finish();
rollback;
