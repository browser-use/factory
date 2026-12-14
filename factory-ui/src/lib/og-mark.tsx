/** The Factory mark for link-preview pictures (satori). */
export function FactoryMark({
  size,
  fill = "#ededed",
}: {
  size: number;
  fill?: string;
}) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 100 100"
      fill={fill}
      aria-hidden="true"
    >
      <path d="M8 88V36l30 16V16l30 22V8h20l8 80z" />
    </svg>
  );
}
