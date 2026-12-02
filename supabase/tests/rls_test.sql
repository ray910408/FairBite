begin;
create extension if not exists pgtap with schema extensions;
select plan(64);

-- 回歸鎖：authenticated 對 public 表的 grant 矩陣必須精確等於預期矩陣。
-- create_room/join_room 是唯一合法寫入入口；這條 pin 住的就是那個前提——
-- 誰若把某表的 grant 改寬成含 insert/delete，這裡就會紅（不用等有人真的繞過 RPC 才發現）。
select results_eq(
  $$
    select table_name::text collate "default", privilege_type::text collate "default"
    from information_schema.role_table_grants
    where grantee = 'authenticated' and table_schema = 'public'
      and privilege_type in ('SELECT','INSERT','UPDATE','DELETE')
    order by 1, 2
  $$,
  $$
    values
      ('dining_history','SELECT'),
      ('draws','SELECT'),
      ('exposure_stats','SELECT'),
      ('location_change_votes','SELECT'),
      ('restaurants','SELECT'),
      ('room_candidates','SELECT'),
      ('room_members','SELECT'),
      -- rooms 兩種權限都已是欄級（SELECT 見 0015、UPDATE 見 0003），
      -- 欄級 grant 不會出現在 role_table_grants，改由下面兩條 role_column_grants 釘住
      ('shortlist_picks','SELECT'),
      ('shortlist_votes','SELECT'),
      ('votes','SELECT')
    order by 1, 2
  $$,
  'authenticated 的 table grant 矩陣精確等於預期（多/少/換一條即紅，擋 insert/delete bypass 回歸）'
);

insert into auth.users (id, email) values
  ('00000000-0000-0000-0000-0000000000a1', 'a@test.dev'),
  ('00000000-0000-0000-0000-0000000000b2', 'b@test.dev');

set local role authenticated;
set local "request.jwt.claims" = '{"sub":"00000000-0000-0000-0000-0000000000a1","role":"authenticated"}';

select lives_ok($$select public.create_room(25.0478, 121.5170)$$, 'A 可建房');
create temp table ctx as select id, code from public.rooms limit 1;

set local "request.jwt.claims" = '{"sub":"00000000-0000-0000-0000-0000000000b2","role":"authenticated"}';
select is((select count(*) from public.rooms)::int, 0, 'B 未加入前看不到房間');
select lives_ok(format($$select public.join_room(%L)$$, (select code from ctx)), 'B 可用邀請碼加入');
select is((select count(*) from public.rooms)::int, 1, 'B 加入後看得到房間');

update public.room_members set budget_max = 900
  where user_id = '00000000-0000-0000-0000-0000000000a1';
select is(
  (select count(*) from public.room_members
    where user_id = '00000000-0000-0000-0000-0000000000a1' and budget_max = 900)::int,
  0, 'B 改不動 A 的成員列');

-- lobby 凍結：房間離開 lobby 後，本人也改不動條件
reset role;
update public.rooms set status = 'candidates' where id = (select id from ctx);
set local role authenticated;
set local "request.jwt.claims" = '{"sub":"00000000-0000-0000-0000-0000000000b2","role":"authenticated"}';
update public.room_members set budget_max = 900
  where user_id = '00000000-0000-0000-0000-0000000000b2';
select is(
  (select count(*) from public.room_members
    where user_id = '00000000-0000-0000-0000-0000000000b2' and budget_max = 900)::int,
  0, '離開 lobby 後本人也改不動條件');

-- join_room 對已開始的房間應拒絕
select is(
  (select public.join_room((select code from ctx))), null,
  'join_room 對已開始的房間回 null（D25：raise 會回滾 attempt）');
reset role;
select is(
  (select count(*) from public.join_attempts
    where user_id = '00000000-0000-0000-0000-0000000000b2')::int,
  2, '失敗的 join 嘗試會留痕（成功 1 + 失敗 1）');
set local role authenticated;
set local "request.jwt.claims" = '{"sub":"00000000-0000-0000-0000-0000000000b2","role":"authenticated"}';

-- 房主（A）也不能直接改 rooms 敏感欄位（status 由 Go 服務管理）
set local "request.jwt.claims" = '{"sub":"00000000-0000-0000-0000-0000000000a1","role":"authenticated"}';
select throws_like(
  format($$update public.rooms set status = 'decided' where id = %L$$, (select id from ctx)),
  '%permission denied%', '欄級 grant 擋掉 status 直改');

-- ============ P2：votes 唯讀 RLS（寫入走 Go，D15/D9）============
reset role;
insert into auth.users (id, email) values
  ('00000000-0000-0000-0000-0000000000c3', 'c@test.dev');
insert into public.restaurants (id, place_id, name, lat, lng, source) values
  ('99999999-9999-9999-9999-999999999901', 'pg-1', '測試餐廳一', 25.04, 121.51, 'google');
insert into public.room_candidates (room_id, restaurant_id, status, probability) values
  ((select id from ctx), '99999999-9999-9999-9999-999999999901', 'kept', 1);
-- 模擬 Go service role 寫入的一張票
insert into public.votes (room_id, user_id, restaurant_id, kind) values
  ((select id from ctx), '00000000-0000-0000-0000-0000000000a1',
   '99999999-9999-9999-9999-999999999901', 'up');

set local role authenticated;
set local "request.jwt.claims" = '{"sub":"00000000-0000-0000-0000-0000000000b2","role":"authenticated"}';
select is(
  (select count(*) from public.restaurants
    where id in (select restaurant_id from public.room_candidates))::int,
  1, '房間成員看得到本房候選引用的餐廳');
select is((select count(*) from public.votes)::int, 1, '成員看得到全房的票');

select throws_like(format(
  $$insert into public.votes (room_id, user_id, restaurant_id, kind)
    values (%L, '00000000-0000-0000-0000-0000000000b2', '99999999-9999-9999-9999-999999999901', 'up')$$,
  (select id from ctx)),
  '%permission denied%', 'authenticated 無 INSERT grant（寫入走 Go）');
select throws_like(
  $$delete from public.votes$$,
  '%permission denied%', 'authenticated 無 DELETE grant（收回也走 Go）');

-- 非成員（C）看不到任何票（D9：policy 否定面）
reset role;
set local role authenticated;
set local "request.jwt.claims" = '{"sub":"00000000-0000-0000-0000-0000000000c3","role":"authenticated"}';
select is(
  (select count(*) from public.restaurants
    where id = '99999999-9999-9999-9999-999999999901')::int,
  0, '非成員看不到其他房間候選引用的餐廳');
select is((select count(*) from public.votes)::int, 0, '非成員看不到任何票');

-- ============ P2：欄級 grant、探索檔位、join 限流、同席紀錄 ============
-- D17：information_schema 只顯示「當前啟用角色」的 grant——不 reset role 的話
-- anon 那半斷言永遠回空（有人 grant 回去也照綠）。先回 postgres 再驗。
reset role;
select results_eq(
  $$
    select column_name::text collate "default"
    from information_schema.role_column_grants
    where grantee = 'authenticated' and table_schema = 'public'
      and table_name = 'rooms' and privilege_type = 'UPDATE'
    order by 1
  $$,
  $$ values ('accessibility_filter'), ('cuisine_filter'), ('exploration'), ('meal_time') $$,
  'rooms 的 UPDATE 欄級 grant 僅 accessibility_filter、cuisine_filter、exploration 與 meal_time');

-- 0015：rooms 的 SELECT 也收成欄級。center_lat/center_lng 不在清單裡是刻意的——
-- 搜尋圓心就是房主建房當下的精確位置，開給同房成員讀等於把房主的家門口攤給
-- 任何拿到邀請碼的人（碼會被轉貼、截圖、群組外流）。
-- 這條把欄位清單釘死：日後有人把 center_* 加回去（或整表 grant select）就會紅。
select results_eq(
  $$
    select column_name::text collate "default"
    from information_schema.role_column_grants
    where grantee = 'authenticated' and table_schema = 'public'
      and table_name = 'rooms' and privilege_type = 'SELECT'
    order by 1
  $$,
  $$ values ('accessibility_filter'), ('code'), ('created_at'), ('cuisine_filter'), ('draw_version'), ('exploration'), ('has_location'), ('host_id'), ('id'), ('meal_time'), ('search_version'), ('status') $$,
  'rooms 的 SELECT 欄級 grant 精確等於預期欄位集合（center_* 加回去即紅）');

-- 同一條防線的行為面。上面比對 catalog，這條實際用同房成員的身分去讀 center_lat。
-- 兩條不是重複：role_column_grants 只看得到 grantee = 'authenticated' 那幾筆，
-- 哪天有人寫成 grant select (center_lat) on rooms to public，authenticated 照樣繼承得到，
-- 而上面那條的結果集不會有任何變化——只有這條會紅。
-- （這正是被刪掉的 has_function_privilege 斷言原本的理由，那兩支內部函式隨中位數方案
--   一起移除後，同一個理由改掛在還活著的那道欄級 grant 上。）
set local role authenticated;
set local "request.jwt.claims" = '{"sub":"00000000-0000-0000-0000-0000000000b2","role":"authenticated"}';
select throws_ok(
  $$select center_lat from public.rooms$$,
  '42501', null,
  '同房成員讀不到 rooms.center_lat：房主的精確位置不外流');
reset role;

select is(
  (select count(*) from information_schema.role_table_grants
    where grantee in ('anon','authenticated') and table_schema = 'public'
      and privilege_type = 'TRUNCATE')::int,
  0, 'anon/authenticated 無 TRUNCATE');

-- 探索檔位：lobby 可調、非 lobby 鎖
reset role;
update public.rooms set status = 'lobby' where id = (select id from ctx);
set local role authenticated;
set local "request.jwt.claims" = '{"sub":"00000000-0000-0000-0000-0000000000a1","role":"authenticated"}';
select lives_ok(
  format($$update public.rooms set exploration = 'explore' where id = %L$$, (select id from ctx)),
  '房主可在 lobby 調探索檔位');
select is(
  (select exploration from public.rooms where id = (select id from ctx)),
  'explore', '檔位已更新');
select lives_ok(
  format($$update public.rooms set meal_time = now() + interval '2 hours' where id = %L$$, (select id from ctx)),
  '房主可在 lobby 設定用餐時間');
select ok(
  (select meal_time is not null from public.rooms where id = (select id from ctx)),
  '用餐時間已寫入');

-- Round 3：菜系過濾開關——host 可在 lobby 切、非 host 寫不進、lobby 外被 guard 擋
set local role authenticated;
set local "request.jwt.claims" = '{"sub":"00000000-0000-0000-0000-0000000000a1","role":"authenticated"}';
update public.rooms set cuisine_filter = true where id = (select id from ctx);
select is((select cuisine_filter from public.rooms where id = (select id from ctx)),
  true, 'host 可在 lobby 開啟菜系過濾');

set local "request.jwt.claims" = '{"sub":"00000000-0000-0000-0000-0000000000b2","role":"authenticated"}';
update public.rooms set cuisine_filter = false where id = (select id from ctx);
select is((select cuisine_filter from public.rooms where id = (select id from ctx)),
  true, '非 host 的 cuisine_filter 更新不生效（rooms_update RLS）');

set local role postgres;
update public.rooms set status = 'candidates' where id = (select id from ctx);
set local role authenticated;
set local "request.jwt.claims" = '{"sub":"00000000-0000-0000-0000-0000000000a1","role":"authenticated"}';
select throws_ok(
  format($$update public.rooms set cuisine_filter = false where id = %L$$, (select id from ctx)),
  '菜系過濾僅能在等待階段調整');
set local role postgres;
update public.rooms set status = 'lobby' where id = (select id from ctx);

-- 無障礙過濾開關：同菜系過濾——host 可在 lobby 切、非 host 寫不進、lobby 外被 guard 擋
set local role authenticated;
set local "request.jwt.claims" = '{"sub":"00000000-0000-0000-0000-0000000000a1","role":"authenticated"}';
update public.rooms set accessibility_filter = true where id = (select id from ctx);
select is((select accessibility_filter from public.rooms where id = (select id from ctx)),
  true, 'host 可在 lobby 開啟無障礙過濾');

set local "request.jwt.claims" = '{"sub":"00000000-0000-0000-0000-0000000000b2","role":"authenticated"}';
update public.rooms set accessibility_filter = false where id = (select id from ctx);
select is((select accessibility_filter from public.rooms where id = (select id from ctx)),
  true, '非 host 的 accessibility_filter 更新不生效（rooms_update RLS）');

set local role postgres;
update public.rooms set status = 'candidates' where id = (select id from ctx);
set local role authenticated;
set local "request.jwt.claims" = '{"sub":"00000000-0000-0000-0000-0000000000a1","role":"authenticated"}';
select throws_ok(
  format($$update public.rooms set accessibility_filter = false where id = %L$$, (select id from ctx)),
  '無障礙過濾僅能在等待階段調整');
set local role postgres;
update public.rooms set status = 'lobby' where id = (select id from ctx);

-- codex #7：query_matches 欄位契約（catalog 面＋行為面各一）
select results_eq(
  $$
    select column_default::text collate "default" from information_schema.columns
    where table_schema = 'public' and table_name = 'room_candidates' and column_name = 'query_matches'
  $$,
  $$ values ('''{}''::text[]') $$,
  'room_candidates.query_matches 存在且 default 空陣列（0021）');
set local role authenticated;
set local "request.jwt.claims" = '{"sub":"00000000-0000-0000-0000-0000000000a1","role":"authenticated"}';
select lives_ok(
  $$select query_matches from public.room_candidates limit 1$$,
  '成員可讀 query_matches（table-level SELECT 涵蓋新欄）');
-- authenticated 對 room_candidates 的不可寫已由檔頭 grant 矩陣 results_eq 釘住（僅 SELECT 一列），不另重複。
reset role;
update public.rooms set status = 'candidates' where id = (select id from ctx);
set local role authenticated;
set local "request.jwt.claims" = '{"sub":"00000000-0000-0000-0000-0000000000a1","role":"authenticated"}';
select throws_ok(
  format($$update public.rooms set exploration = 'familiar' where id = %L$$, (select id from ctx)),
  '探索檔位僅能在等待階段調整');
select throws_ok(
  format($$update public.rooms set meal_time = now() + interval '3 hours' where id = %L$$, (select id from ctx)),
  '用餐時間僅能在等待階段調整');

-- join_room 限流：一分鐘內第 11 次嘗試被拒（先灌 10 筆再打）
reset role;
insert into public.join_attempts (user_id)
  select '00000000-0000-0000-0000-0000000000b2' from generate_series(1, 10);
set local role authenticated;
set local "request.jwt.claims" = '{"sub":"00000000-0000-0000-0000-0000000000b2","role":"authenticated"}';
select throws_ok($$select public.join_room('XXXXXX')$$, '嘗試過於頻繁，請稍後再試');

-- 同席紀錄只看得到自己的
reset role;
insert into public.dining_history (user_id, restaurant_id, room_id) values
  ('00000000-0000-0000-0000-0000000000a1', '99999999-9999-9999-9999-999999999901', (select id from ctx)),
  ('00000000-0000-0000-0000-0000000000b2', '99999999-9999-9999-9999-999999999901', (select id from ctx));
set local role authenticated;
set local "request.jwt.claims" = '{"sub":"00000000-0000-0000-0000-0000000000b2","role":"authenticated"}';
select is((select count(*) from public.dining_history)::int, 1, '只看得到自己的同席紀錄');

-- ============ 0004：profiles 可見性收緊 + 邀請碼 12 碼 ============
-- B 與 A 同房、C 無共同房。B 的可見集合精確等於 {自己, A}——同房互查保住
-- （RoomPage 的 room_members embed 路徑），無共同房的 C 不可見。
select results_eq(
  $$select id from public.profiles order by id$$,
  $$values ('00000000-0000-0000-0000-0000000000a1'::uuid),
           ('00000000-0000-0000-0000-0000000000b2'::uuid)$$,
  'B 看得到自己與同房的 A，看不到無共同房的 C');
set local "request.jwt.claims" = '{"sub":"00000000-0000-0000-0000-0000000000c3","role":"authenticated"}';
select is((select count(*) from public.profiles)::int, 1, '無共同房間者只看得到自己的 profile');
select is(length((select code from ctx)), 12, '新房邀請碼為 12 碼');

-- P3 餐後評分：自己的紀錄可評分，別人的碰不到（欄級 grant 只開 rating）
reset role;
select results_eq(
  $$
    select column_name::text collate "default"
    from information_schema.role_column_grants
    where grantee = 'authenticated' and table_schema = 'public'
      and table_name = 'dining_history' and privilege_type = 'UPDATE'
  $$,
  $$ values ('rating') $$,
  'dining_history 的 UPDATE 欄級 grant 僅 rating');

set local role authenticated;
set local "request.jwt.claims" = '{"sub":"00000000-0000-0000-0000-0000000000b2","role":"authenticated"}';
update public.dining_history set rating = 4
  where user_id = '00000000-0000-0000-0000-0000000000b2';
select is(
  (select rating from public.dining_history
    where user_id = '00000000-0000-0000-0000-0000000000b2'),
  4, 'B 可評自己的同席紀錄');
update public.dining_history set rating = 1
  where user_id = '00000000-0000-0000-0000-0000000000a1';
-- 空斷言陷阱（OV#14）：B 的 RLS 本來就看不到 A 的列，在 B 的 context 下數恆為 0、
-- RLS 壞了也綠。必須 reset role 用特權視角數（比照 rls_test.sql:70 的既有寫法）。
reset role;
select is(
  (select count(*) from public.dining_history
    where user_id = '00000000-0000-0000-0000-0000000000a1' and rating is not null)::int,
  0, 'B 改不動 A 的評分');
-- 0003 的 rating CHECK 至今無測試，順手釘住（eng review Test Review）
select throws_ok(
  $$update public.dining_history set rating = 6
     where user_id = '00000000-0000-0000-0000-0000000000b2'$$,
  '23514', null, 'rating 超界被 CHECK 擋下');

-- D5：非字串元素在 DB 邊界就擋，堵掉「LoadMembers unmarshal 失敗 → 全房 500」
reset role;
select throws_ok(
  $$update public.room_members set cuisines = '["japanese", 5]'::jsonb
     where user_id = '00000000-0000-0000-0000-0000000000b2'$$,
  '23514', null,
  'cuisines 非字串元素被 CHECK 擋下');

-- ADR-0002：紀錄跟人 —— 刪房不得抹掉同席紀錄
reset role;
delete from public.rooms where id = (select id from ctx);
select is(
  (select count(*) from public.dining_history
    where user_id = '00000000-0000-0000-0000-0000000000a1' and room_id is null)::int,
  1, '刪房後同席紀錄仍在，room_id 轉為 null');

-- ============ 0016：cuisine_tags 回填 ============
-- migration 的回填只在套用時跑一次，測試無從重放，所以這裡複製同一段 UPDATE 驗「邏輯正確」。
-- 複製的風險直說：這條測綠不代表 0016 裡真的有這段：兩邊逐字相同是靠人維持的，改一邊要改兩邊。
reset role;
insert into public.restaurants (id, place_id, name, lat, lng, source, primary_type, cuisine_tags) values
  ('99999999-9999-9999-9999-999999999911', 'pg-bf-1', '三明治店', 25.04, 121.51, 'google',
   'sandwich_shop', '[]'::jsonb),
  ('99999999-9999-9999-9999-999999999912', 'pg-bf-2', '早午餐店', 25.04, 121.51, 'google',
   'brunch_restaurant', '[]'::jsonb),
  -- 第三列已經有 light_meal（模擬回填後重跑，或 provider 已自癒過的列）
  ('99999999-9999-9999-9999-999999999913', 'pg-bf-3', '熟食店', 25.04, 121.51, 'google',
   'deli', '["light_meal"]'::jsonb);

-- 跑兩次：第二次必須是 no-op，否則 where 的守衛沒擋住重複串接
do $$
begin
  for i in 1..2 loop
    update public.restaurants
    set cuisine_tags = cuisine_tags || '["light_meal"]'::jsonb
    where primary_type in ('sandwich_shop', 'salad_shop', 'deli')
      and not cuisine_tags @> '["light_meal"]'::jsonb;

    update public.restaurants
    set cuisine_tags = cuisine_tags || '["breakfast"]'::jsonb
    where primary_type = 'brunch_restaurant'
      and not cuisine_tags @> '["breakfast"]'::jsonb;
  end loop;
end $$;

select is(
  (select cuisine_tags from public.restaurants where place_id = 'pg-bf-1'),
  '["light_meal"]'::jsonb, 'sandwich_shop 的空 tags 補到 light_meal');
select is(
  (select cuisine_tags from public.restaurants where place_id = 'pg-bf-2'),
  '["breakfast"]'::jsonb, 'brunch_restaurant 的空 tags 補到 breakfast');
-- 冪等：已含該標籤的列不得被再串一次（比對整個陣列，元素順序與重複都釘住）
select is(
  (select cuisine_tags from public.restaurants where place_id = 'pg-bf-3'),
  '["light_meal"]'::jsonb, '已含 light_meal 的 deli 不重複串接（回填冪等）');

-- ============ 0018：cantonese/hotpot 回填 ============
-- 與 0016 段同款：複製 migration 的 UPDATE 驗邏輯，改一邊要改兩邊。
reset role;
insert into public.restaurants (id, place_id, name, lat, lng, source, primary_type, cuisine_tags) values
  ('99999999-9999-9999-9999-999999999921', 'pg-bf-4', '港式餐廳', 25.04, 121.51, 'google',
   'cantonese_restaurant', '[]'::jsonb),
  ('99999999-9999-9999-9999-999999999922', 'pg-bf-5', '火鍋店', 25.04, 121.51, 'google',
   'hot_pot_restaurant', '[]'::jsonb),
  -- 已含 cantonese 的飲茶列（模擬重跑/已自癒）
  ('99999999-9999-9999-9999-999999999923', 'pg-bf-6', '飲茶樓', 25.04, 121.51, 'google',
   'dim_sum_restaurant', '["cantonese"]'::jsonb);

do $$
begin
  for i in 1..2 loop
    update public.restaurants
    set cuisine_tags = cuisine_tags || '["cantonese"]'::jsonb
    where primary_type in ('cantonese_restaurant', 'dim_sum_restaurant')
      and not cuisine_tags @> '["cantonese"]'::jsonb;

    update public.restaurants
    set cuisine_tags = cuisine_tags || '["dimsum"]'::jsonb
    where primary_type = 'dim_sum_restaurant'
      and not cuisine_tags @> '["dimsum"]'::jsonb;

    update public.restaurants
    set cuisine_tags = cuisine_tags || '["hotpot"]'::jsonb
    where primary_type = 'hot_pot_restaurant'
      and not cuisine_tags @> '["hotpot"]'::jsonb;
  end loop;
end $$;

select is(
  (select cuisine_tags from public.restaurants where place_id = 'pg-bf-4'),
  '["cantonese"]'::jsonb, 'cantonese_restaurant 的空 tags 補到 cantonese');
select is(
  (select cuisine_tags from public.restaurants where place_id = 'pg-bf-5'),
  '["hotpot"]'::jsonb, 'hot_pot_restaurant 的空 tags 補到 hotpot');
select is(
  (select cuisine_tags from public.restaurants where place_id = 'pg-bf-6'),
  '["cantonese", "dimsum"]'::jsonb, '已含 cantonese 的飲茶列補上 dimsum，且重跑不重複串接');

-- ============ 0019：清除既存 sichuan 選項 ============
-- 與 0016/0018 段同款：複製 migration 的 UPDATE 驗邏輯，改一邊要改兩邊。
reset role;
-- Recreate the pre-20260905000100 historical state only for the old migration fixture;
-- restore the exact current constraint immediately after its cleanup runs.
create temp table cuisine_constraint_definition as
  select pg_get_constraintdef(oid) as definition from pg_constraint
  where conrelid='public.room_members'::regclass and conname='room_members_cuisines_bounds';
alter table public.room_members drop constraint room_members_cuisines_bounds;
insert into public.rooms (id, host_id, center_lat, center_lng) values
  ('88888888-8888-8888-8888-888888888901', '00000000-0000-0000-0000-0000000000a1', 25.04, 121.51);
insert into public.room_members (room_id, user_id) values
  ('88888888-8888-8888-8888-888888888901', '00000000-0000-0000-0000-0000000000a1');
update public.room_members
set cuisines = '["sichuan", "japanese"]'::jsonb
where room_id = '88888888-8888-8888-8888-888888888901'
  and user_id = '00000000-0000-0000-0000-0000000000a1';
update public.profiles
set default_prefs = '{"cuisines":["sichuan","thai"],"budget_max":800}'::jsonb
where id = '00000000-0000-0000-0000-0000000000a1';

-- 跑兩次：第二次必須是 no-op，證明一次性出清可安全重跑。
do $$
begin
  for i in 1..2 loop
    update public.room_members
    set cuisines = cuisines - 'sichuan'
    where cuisines @> '["sichuan"]'::jsonb;

    update public.profiles
    set default_prefs = jsonb_set(default_prefs, '{cuisines}',
      (default_prefs->'cuisines') - 'sichuan')
    where default_prefs->'cuisines' @> '["sichuan"]'::jsonb;
  end loop;
end $$;

select is(
  (select cuisines from public.room_members
    where room_id = '88888888-8888-8888-8888-888888888901'
      and user_id = '00000000-0000-0000-0000-0000000000a1'),
  '["japanese"]'::jsonb, 'room_members.cuisines 清掉 sichuan 並保留其餘選項');
do $$ begin
  execute 'alter table public.room_members add constraint room_members_cuisines_bounds ' ||
    (select definition from cuisine_constraint_definition);
end $$;
select is(
  (select default_prefs->'cuisines' from public.profiles
    where id = '00000000-0000-0000-0000-0000000000a1'),
  '["thai"]'::jsonb, 'profiles.default_prefs 清掉 sichuan 並保留其餘選項');

-- ============ 0023：清除 servesVegetarianFood 誤標 ============
-- 與 0016/0018 段同款：複製 migration 的 UPDATE 驗邏輯，改一邊要改兩邊。
-- B 列釘住 coalesce 的 NULL 路徑，對應 0023 檔頭的 outside-voice #3。
-- D 列（mock 出身）釘住 source 限定：策展資料不帶 gTags 的缺陷，不得被清。
reset role;
insert into public.restaurants (id, place_id, name, lat, lng, source, primary_type, cuisine_tags) values
  ('99999999-9999-9999-9999-999999999931', 'pg-svf-a', '雞肉餐廳', 25.04, 121.51, 'google',
   'chicken_restaurant', '["vegetarian_friendly"]'::jsonb),
  ('99999999-9999-9999-9999-999999999932', 'pg-svf-b', 'NULL primary type 餐廳', 25.04, 121.51, 'google',
   null, '["vegetarian_friendly"]'::jsonb),
  ('99999999-9999-9999-9999-999999999933', 'pg-svf-c', '真素食餐廳', 25.04, 121.51, 'google',
   'vegetarian_restaurant', '["vegetarian_friendly"]'::jsonb),
  ('99999999-9999-9999-9999-999999999934', 'pg-svf-d', '復興清粥小菜（策展）', 25.04, 121.51, 'mock',
   'restaurant', '["taiwanese", "vegetarian_friendly"]'::jsonb);

-- 跑兩次：第二次必須是 no-op。冪等在本輪不是形式要求——Go server（Render）與 migration
-- （GitHub Actions）的部署先後沒有定義，順序反了就要重跑本檔，見 0023 檔頭。
do $$
begin
  for i in 1..2 loop
    update public.restaurants
    set cuisine_tags = cuisine_tags - 'vegetarian_friendly'
    where cuisine_tags @> '["vegetarian_friendly"]'::jsonb
      and source = 'google'
      and coalesce(primary_type, '') not in ('vegetarian_restaurant', 'vegan_restaurant');
  end loop;
end $$;

select is(
  (select cuisine_tags from public.restaurants where place_id = 'pg-svf-a'),
  '[]'::jsonb, '葷類餐廳的 vegetarian_friendly 誤標已清除');
select is(
  (select cuisine_tags from public.restaurants where place_id = 'pg-svf-b'),
  '[]'::jsonb, 'primary_type NULL 列仍由 coalesce 清除 vegetarian_friendly');
select is(
  (select cuisine_tags from public.restaurants where place_id = 'pg-svf-c'),
  '["vegetarian_friendly"]'::jsonb, '真素食餐廳保留 vegetarian_friendly');
select is(
  (select cuisine_tags from public.restaurants where place_id = 'pg-svf-d'),
  '["taiwanese", "vegetarian_friendly"]'::jsonb, 'mock 出身的策展列不受清理影響');

-- ============ 0024：type 普查後的快取對映對帳 ============
-- 與 0016/0018/0023 段同款：複製 migration 的 UPDATE 驗邏輯，改一邊要改兩邊。
-- B 列釘住 coalesce 的 NULL 路徑並確認清理不誤傷同列其他 tag；
-- C 列釘住「清理與回填不重疊」——同一列先躲過清理再拿到回填。
-- G 列（mock 出身、noodle_shop）是阿宗麵線那組策展 fixture：清理限定 source 就是為了它。
reset role;
insert into public.restaurants (id, place_id, name, lat, lng, source, primary_type, cuisine_tags) values
  ('99999999-9999-9999-9999-999999999947', 'pg-remap-g', '阿宗麵線（策展）', 25.04, 121.51, 'mock',
   'noodle_shop', '["taiwanese", "noodle"]'::jsonb),
  ('99999999-9999-9999-9999-999999999941', 'pg-remap-a', '港式茶餐廳', 25.04, 121.51, 'google',
   'chinese_restaurant', '["taiwanese"]'::jsonb),
  ('99999999-9999-9999-9999-999999999942', 'pg-remap-b', 'NULL primary type 餐廳', 25.04, 121.51, 'google',
   null, '["taiwanese", "japanese"]'::jsonb),
  ('99999999-9999-9999-9999-999999999943', 'pg-remap-c', '真台菜餐廳', 25.04, 121.51, 'google',
   'taiwanese_restaurant', '[]'::jsonb),
  ('99999999-9999-9999-9999-999999999944', 'pg-remap-d', '歐式餐廳', 25.04, 121.51, 'google',
   'european_restaurant', '[]'::jsonb),
  ('99999999-9999-9999-9999-999999999945', 'pg-remap-e', '咖哩專門店', 25.04, 121.51, 'google',
   'japanese_curry_restaurant', '[]'::jsonb),
  ('99999999-9999-9999-9999-999999999946', 'pg-remap-f', '燒肉店', 25.04, 121.51, 'google',
   'yakiniku_restaurant', '["japanese"]'::jsonb);

-- 跑兩次：第二次必須是 no-op（同 0023，部署順序未定義時本檔要能重跑）。
do $$
begin
  for i in 1..2 loop
    update public.restaurants
    set cuisine_tags = cuisine_tags - 'taiwanese'
    where cuisine_tags @> '["taiwanese"]'::jsonb
      and source = 'google'
      and coalesce(primary_type, '') <> 'taiwanese_restaurant';

    update public.restaurants
    set cuisine_tags = cuisine_tags || '["taiwanese"]'::jsonb
    where primary_type = 'taiwanese_restaurant'
      and not cuisine_tags @> '["taiwanese"]'::jsonb;

    update public.restaurants
    set cuisine_tags = cuisine_tags || '["western"]'::jsonb
    where primary_type in ('western_restaurant', 'european_restaurant')
      and not cuisine_tags @> '["western"]'::jsonb;

    update public.restaurants
    set cuisine_tags = cuisine_tags || '["japanese"]'::jsonb
    where primary_type in ('japanese_izakaya_restaurant', 'yakiniku_restaurant', 'japanese_curry_restaurant')
      and not cuisine_tags @> '["japanese"]'::jsonb;
  end loop;
end $$;

select is(
  (select cuisine_tags from public.restaurants where place_id = 'pg-remap-a'),
  '[]'::jsonb, 'chinese_restaurant 推定來的 taiwanese 已清除');
select is(
  (select cuisine_tags from public.restaurants where place_id = 'pg-remap-b'),
  '["japanese"]'::jsonb, 'primary_type NULL 列由 coalesce 清除 taiwanese，同列其他 tag 不受影響');
select is(
  (select cuisine_tags from public.restaurants where place_id = 'pg-remap-c'),
  '["taiwanese"]'::jsonb, 'taiwanese_restaurant 躲過清理並取得回填');
select is(
  (select cuisine_tags from public.restaurants where place_id = 'pg-remap-d'),
  '["western"]'::jsonb, 'european_restaurant 回填 western');
select is(
  (select cuisine_tags from public.restaurants where place_id = 'pg-remap-e'),
  '["japanese"]'::jsonb, 'japanese_curry_restaurant 回填 japanese');
select is(
  (select cuisine_tags from public.restaurants where place_id = 'pg-remap-f'),
  '["japanese"]'::jsonb, '已有 japanese 的列重跑不產生重複元素');
select is(
  (select cuisine_tags from public.restaurants where place_id = 'pg-remap-g'),
  '["taiwanese", "noodle"]'::jsonb, 'mock 出身的 noodle_shop 策展列保留 taiwanese');
select * from finish();
rollback;
