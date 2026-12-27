// Template is what the lines of one kind have in common, the places where they
// differ dimmed.
export function Template({ text }: { text: string }) {
  return text.split(/(<\*>)/).map((part, i) =>
    part === "<*>" ? (
      <span key={i} className="ph">
        {part}
      </span>
    ) : (
      part
    ),
  );
}
