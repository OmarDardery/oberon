// Typing as you go in a text field.
//
// It compares the field with what was sent already and sends the difference:
// Backspaces for what went away, then the new text. That works on phone
// keyboards, which report a word while it is still being composed, correct it
// afterwards, and send no reliable key events. The field starts with a space,
// so a Backspace in an otherwise empty field still shows up.

const SENTINEL = ' ';

// typing watches a field and calls out.text(s), out.backspace() and
// out.enter(). live says whether to do that now.
export function typing(input, out, live = () => true) {
  let composing = false;
  let sent = ''; // what the other side has of the field's text

  function reset() {
    sent = '';
    if (live()) {
      input.value = SENTINEL;
      input.setSelectionRange(1, 1);
    }
  }

  function diff() {
    if (!live()) return;
    const v = input.value;
    if (!v.startsWith(SENTINEL)) {
      // The leading space was deleted. With no text left that is one
      // Backspace; otherwise the keyboard replaced the whole field.
      if (!v && !sent) out.backspace();
      else sendDiff(v);
      if (!composing) reset();
      return;
    }
    sendDiff(v.slice(SENTINEL.length));
    // Start afresh between words, so the field doesn't grow without end. Not
    // during a composition: the keyboard would lose track of its word.
    if (!composing && /\s$/.test(sent)) reset();
  }

  function sendDiff(text) {
    const old = Array.from(sent);
    const now = Array.from(text);
    let same = 0;
    while (same < old.length && same < now.length && old[same] === now[same]) same++;
    for (let i = same; i < old.length; i++) out.backspace();
    now
      .slice(same)
      .join('')
      .split('\n')
      .forEach((part, i) => {
        if (i > 0) out.enter();
        if (part) out.text(part);
      });
    sent = text;
  }

  // finish sends everything typed so far and starts afresh. It runs before a
  // button's key, which acts on the other side and not on this field.
  function finish() {
    diff();
    if (composing) {
      // Leaving the field is the only way to end the keyboard's composition.
      input.blur();
      composing = false;
      reset();
      input.focus();
      return;
    }
    reset();
  }

  input.addEventListener('compositionstart', () => (composing = true));
  input.addEventListener('compositionend', () => {
    composing = false;
    diff();
  });
  input.addEventListener('input', diff);
  input.addEventListener('keydown', (e) => {
    if (!live() || e.isComposing || e.key !== 'Enter') return;
    e.preventDefault();
    finish();
    out.enter();
  });
  return { reset, finish };
}
