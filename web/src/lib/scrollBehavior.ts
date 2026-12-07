// 程式觸發的捲動（房間頁換階段、頁首橫幅浮現）：系統要求減少動態時不做平滑捲動
export function scrollBehavior(): ScrollBehavior {
  return matchMedia('(prefers-reduced-motion: reduce)').matches ? 'auto' : 'smooth'
}
