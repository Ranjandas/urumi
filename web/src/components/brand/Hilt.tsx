/**
 * The plain urumi grip: a bound handle between two brass plates, with a bow to guard the knuckles. It lies along
 * y = 90 with the blade entering from the left at x = 55. `corded` draws the rope binding, which blurs at small sizes.
 */
export function Hilt({ corded }: { corded: boolean }) {
  return (
    <>
      {corded ? (
        <>
          <path d="M57 85.6H87V94.4H57Z" fill="var(--gripdeep)" />
          <path
            d="M60.5 85.2V94.8M64.3 85.2V94.8M68.2 85.2V94.8M72.0 85.2V94.8M75.8 85.2V94.8M79.7 85.2V94.8M83.5 85.2V94.8"
            stroke="var(--grip)"
            strokeWidth="3.3"
            strokeLinecap="round"
          />
        </>
      ) : (
        <path d="M59 84.8C65 83.2 79 83.2 86 84.8V95.2C79 96.8 65 96.8 59 95.2Z" fill="var(--grip)" />
      )}
      <path
        d="M55 80.5h1.6a2 2 0 0 1 2 2v15a2 2 0 0 1-2 2H55a2 2 0 0 1-2-2v-15a2 2 0 0 1 2-2zM87.4 81.5h1.4a2 2 0 0 1 2 2v13a2 2 0 0 1-2 2h-1.4a2 2 0 0 1-2-2v-13a2 2 0 0 1 2-2z"
        fill="var(--brass)"
      />
      <path
        d="M55.8 97.5C55.8 104.5 59.5 106.5 65 106.5H80C85.5 106.5 88.1 103.5 88.1 97.5"
        stroke="var(--brass)"
        strokeWidth="3"
        strokeLinecap="round"
      />
    </>
  );
}
