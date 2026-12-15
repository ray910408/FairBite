-- 僅允許本人接收自己仍在的房間訊號。Go 以投票交易內的成員清單決定收件人，
-- 已開啟的訂閱不會因離席自動失效，所以不能只在訂閱時查房籍。
create policy vote_refresh_receive on realtime.messages
for select to authenticated
using (
  extension = 'broadcast'
  and topic = (select realtime.topic())
  and topic in (
    select 'vote:' || m.user_id::text || ':' || m.room_id::text
    from public.room_members m where m.user_id = (select auth.uid())
  )
);
