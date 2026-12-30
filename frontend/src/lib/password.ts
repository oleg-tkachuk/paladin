// A password made for someone else: random, long enough for the server, and
// free of the letters that read alike when it is typed from a screen.

/** Letters, digits and signs, without I, l, O, 0 and 1. */
const ALPHABET =
  "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789-_+=@#%";

/** At 6 bits a character, 120 bits. */
export const GENERATED_PASSWORD_LENGTH = 20;

/** A new random password. */
export function generatePassword(): string {
  const bytes = crypto.getRandomValues(
    new Uint8Array(GENERATED_PASSWORD_LENGTH),
  );
  // The alphabet has 64 characters, which divide 256: no character is likelier.
  return Array.from(bytes, (b) => ALPHABET[b % ALPHABET.length]).join("");
}
