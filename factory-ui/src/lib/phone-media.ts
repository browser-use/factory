// A phone held sideways is still a phone: short and touch-only means the phone layout at any width.
// Keep in step with the max-md and md variants in styles/globals.css.
export const PHONE =
  "(max-width: 767px), (max-height: 500px) and (pointer: coarse)";
export const WIDE =
  "(min-width: 768px) and (min-height: 501px), (min-width: 768px) and (pointer: fine)";
