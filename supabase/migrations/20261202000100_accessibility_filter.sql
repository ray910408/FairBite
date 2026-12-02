-- 無障礙過濾：Google Places accessibilityOptions.wheelchairAccessibleEntrance。
-- null = Google 沒給（2026-12 實測台北兩區約一半），不是「否」；只有明確 false 會被過濾排除。
-- 同物件的座位／停車欄位不收：實測百貨內入口可進的店也標 false，像預設值而非回報。
alter table public.restaurants add column wheelchair_entrance boolean;

alter table public.rooms add column accessibility_filter boolean not null default false;
grant update (accessibility_filter) on public.rooms to authenticated;
grant select (accessibility_filter) on public.rooms to authenticated;

-- 本體同 20261022000100_security_hardening.sql，只加無障礙過濾的 lobby 限制。
create or replace function public.guard_room_columns()
returns trigger language plpgsql set search_path = public as $$
begin
  if current_user in ('postgres', 'service_role', 'supabase_admin') then return new; end if;
  if new.status is distinct from old.status
     or new.code is distinct from old.code
     or new.host_id is distinct from old.host_id
     or new.center_lat is distinct from old.center_lat
     or new.center_lng is distinct from old.center_lng
     or new.draw_version is distinct from old.draw_version
     or new.search_version is distinct from old.search_version
     or new.delete_version is distinct from old.delete_version then
    raise exception '僅系統可修改房間狀態欄位';
  end if;
  if new.exploration is distinct from old.exploration and old.status <> 'lobby' then
    raise exception '探索檔位僅能在等待階段調整';
  end if;
  if new.meal_time is distinct from old.meal_time and old.status <> 'lobby' then
    raise exception '用餐時間僅能在等待階段調整';
  end if;
  if new.cuisine_filter is distinct from old.cuisine_filter and old.status <> 'lobby' then
    raise exception '菜系過濾僅能在等待階段調整';
  end if;
  if new.accessibility_filter is distinct from old.accessibility_filter and old.status <> 'lobby' then
    raise exception '無障礙過濾僅能在等待階段調整';
  end if;
  return new;
end $$;
