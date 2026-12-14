export const count = (value: number) => value.toLocaleString("en-US");

export const usd = (value: number) =>
  `$${value !== 0 && value < 100 ? value.toFixed(2) : count(Math.round(value))}`;
