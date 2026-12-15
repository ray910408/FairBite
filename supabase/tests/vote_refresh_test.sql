begin;
create extension if not exists pgtap with schema extensions;
select plan(4);

insert into auth.users(id,email) values
  ('fb800000-0000-4000-8000-000000000001','refresh-a@test.dev'),
  ('fb800000-0000-4000-8000-000000000002','refresh-b@test.dev');
insert into public.rooms(id,host_id,center_lat,center_lng) values
  ('fb800000-0000-4000-8000-000000000010','fb800000-0000-4000-8000-000000000001',25,121);
insert into public.room_members(room_id,user_id) values
  ('fb800000-0000-4000-8000-000000000010','fb800000-0000-4000-8000-000000000001'),
  ('fb800000-0000-4000-8000-000000000010','fb800000-0000-4000-8000-000000000002');
select realtime.send('{}', 'refresh',
  'vote:fb800000-0000-4000-8000-000000000002:fb800000-0000-4000-8000-000000000010', true);

set local role authenticated;
set local "request.jwt.claims" = '{"sub":"fb800000-0000-4000-8000-000000000002","role":"authenticated"}';
select is((select count(*) from realtime.messages where topic = realtime.topic()), 1::bigint,
  'the intended member can receive a refresh');
select throws_ok($$insert into realtime.messages(topic, extension, event, private, payload)
  values (realtime.topic(), 'broadcast', 'refresh', true, '{}')$$, '42501', null,
  'members cannot publish refresh messages');

set local "request.jwt.claims" = '{"sub":"fb800000-0000-4000-8000-000000000001","role":"authenticated"}';
select is((select count(*) from realtime.messages where topic = realtime.topic()), 0::bigint,
  'another member cannot subscribe to the recipient topic');
reset role;
delete from public.room_members where user_id='fb800000-0000-4000-8000-000000000002';
set local role authenticated;
set local "request.jwt.claims" = '{"sub":"fb800000-0000-4000-8000-000000000002","role":"authenticated"}';
select is((select count(*) from realtime.messages where topic = realtime.topic()), 0::bigint,
  'a departed member cannot rejoin the old topic');
select * from finish();
rollback;
