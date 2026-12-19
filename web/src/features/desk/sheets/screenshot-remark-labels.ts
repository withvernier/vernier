import type { Locale } from "@/lib/i18n";

interface Labels {
  select: string;
  keys: string;
  note: string;
  draft: string;
}

export const screenshotLabels: Record<Locale, Labels> = {
  ru: {
    select: "Выделите область на снимке",
    keys: "Стрелки для перемещения, Shift + стрелки для изменения размера",
    note: "Что исправить в этой области?",
    draft: "Добавить в черновик возврата",
  },
  en: {
    select: "Select an area on the screenshot",
    keys: "Use arrows to move, Shift + arrows to resize",
    note: "What should change in this area?",
    draft: "Add to return draft",
  },
  "zh-CN": {
    select: "在截图上选择区域",
    keys: "使用方向键移动，Shift + 方向键调整大小",
    note: "此区域有什么需要修改的地方？",
    draft: "添加到退回草稿",
  },
  ja: {
    select: "スクリーンショットの範囲を選択",
    keys: "矢印キーで移動、Shift + 矢印キーでサイズ変更",
    note: "この範囲の修正点は？",
    draft: "差し戻しの下書きに追加",
  },
  de: {
    select: "Bereich im Screenshot auswählen",
    keys: "Mit Pfeilen verschieben, mit Umschalt + Pfeilen die Größe ändern",
    note: "Was soll sich hier ändern?",
    draft: "Zum Rückgabeentwurf hinzufügen",
  },
  es: {
    select: "Selecciona un área de la captura",
    keys: "Flechas para mover, Mayús + flechas para cambiar el tamaño",
    note: "¿Qué hay que corregir aquí?",
    draft: "Añadir al borrador de devolución",
  },
  fr: {
    select: "Sélectionnez une zone de la capture",
    keys: "Flèches pour déplacer, Maj + flèches pour redimensionner",
    note: "Que faut-il corriger ici ?",
    draft: "Ajouter au brouillon de retour",
  },
  ko: {
    select: "스크린샷에서 영역 선택",
    keys: "화살표 키로 이동, Shift + 화살표 키로 크기 조절",
    note: "이 영역에서 무엇을 수정해야 하나요?",
    draft: "반려 초안에 추가",
  },
  "pt-BR": {
    select: "Selecione uma área na captura",
    keys: "Use as setas para mover e Shift + setas para redimensionar",
    note: "O que deve ser corrigido aqui?",
    draft: "Adicionar ao rascunho de devolução",
  },
};
