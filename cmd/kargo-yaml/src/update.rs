//! `kargo-yaml update <updates-json>` sets the values of scalars in the YAML
//! document on stdin and writes the result to stdout, keeping everything else,
//! comments and formatting included, as it was:
//!
//!     kargo-yaml update '{"updates":[{"key":"image.tag","path":["image","tag"],"value":"v2"}]}' \
//!         < values.yaml > values.yaml.new
//!
//! Each update names a scalar of the first document by its path from the
//! root: one mapping key or sequence index per step. Its `value` is written as
//! it is given; rendering and quoting it is up to the caller. `key` is the
//! path as the user wrote it, and is only used in error messages.
//!
//! This follows `SetValuesInBytes` of Kargo's Go package `pkg/yaml`, which
//! decodes the document into a yaml.v3 node tree to find where each scalar
//! starts and then rewrites those lines: a line keeps what comes before the
//! scalar, then has the new value.
//! Of several updates to one scalar, the last one given wins. As with
//! bufio.Scanner, lines end in a line feed, a carriage return before it is
//! dropped, and a line of 1 MiB or more is an error.
//!
//! Rather than hold the document, it is read twice: once as a stream of parser
//! events, keeping only the path being walked, to find where each scalar
//! starts and ends, and then a line at a time to rewrite it. So stdin must be a file
//! that can be rewound. Memory is bounded by the longest line, the largest
//! scalar or key, the nesting depth and the number of updates.
//!
//! Where `SetValuesInBytes` fails, this does too, and the output is otherwise
//! the same, except where `SetValuesInBytes` is wrong or cannot cope:
//!
//! - `SetValuesInBytes` drops the rest of the line from where the scalar
//!   starts: the old value and whatever follows it, such as a comment or, in a
//!   flow collection, the rest of the collection, which leaves the document
//!   malformed. So, of several updates to one line, only the last one given
//!   is applied. Here, only the old value is replaced, what follows it is
//!   kept, and every update to a line is applied.
//! - `SetValuesInBytes` keeps the lines after the first of a scalar that spans
//!   several, a block scalar's content or a plain or quoted scalar's
//!   continuation lines, which then read as part of the new value. Here, the
//!   whole old value is replaced. See `rewrite`.
//! - `SetValuesInBytes` puts a space before the new value unless what comes
//!   before it ends in one, which it needs for an omitted value (`key:` or
//!   `-`), but which also turns `[1, 2]` into `[ x, 2]`, `a:<tab>b` into
//!   `a:<tab> x`, and a document that is a single scalar into ` x`. Here, a
//!   space is added only after a `:` or `-`. Block mappings and sequences
//!   otherwise put a space or a line break before a value, so their output is
//!   unchanged but for a tab before the value.
//! - yaml.v3 counts columns in characters, which `SetValuesInBytes` uses as a
//!   byte offset, so it cuts a line that has non-ASCII text before the scalar
//!   in the wrong place. Here, the line is cut where the scalar starts.
//! - yaml.v3 does not count a byte order mark in columns, yet the line
//!   `SetValuesInBytes` cuts holds it. Here, it is kept.
//! - yaml.v3 counts a carriage return without a line feed as a line break,
//!   while bufio.Scanner does not, so `SetValuesInBytes` rewrites the wrong
//!   line after one. Here, the scalar is found on the line that holds it.
//! - A sequence index past the end of the sequence, or negative, makes
//!   `SetValuesInBytes` panic. Here, it is an error.
//! - yaml.v3 matches a key that is an alias (`*name: value`) by the alias's
//!   name. Here, such a key matches nothing.
//! - yaml.v3 places an omitted value in a flow mapping (`{a: }`) at the next
//!   token, and here, right after the `:`, which differs when there are
//!   spaces between them.
//! - yaml.v3 parses YAML 1.1, and this parser YAML 1.2, and they disagree on
//!   some syntax: yaml.v3 reads `{a:}` as a mapping with the key `a:`, and
//!   this parser, with the key `a`.
//! - yaml.v3 decodes UTF-16 documents, which `SetValuesInBytes` then rewrites
//!   as if they were UTF-8. Here, they are an error.
//! - More than 255 nested block collections, or 255 nested flow collections,
//!   and more anchors than `MAX_ANCHORS`, are errors here.
//! - Error messages for malformed YAML differ.

use std::borrow::Cow;
use std::fs::File;
use std::io::{self, BufRead, BufReader, BufWriter, Read, Seek, SeekFrom, Write};
use std::os::fd::AsFd;

use granit_parser::{ErrorKind, Event, FallibleBufferedInput, InputIoError, Parser, Span};

/// The longest line, in bytes, without its line feed, is one less than this.
/// `SetValuesInBytes` reads lines with a bufio.Scanner whose buffer, of this
/// size, must hold a line and its line feed.
const MAX_LINE_BYTES: usize = 1 << 20;

/// The most anchors a document may define. The parser remembers the name of
/// each one so that it can tell whether an alias refers to one. Values files
/// define a handful, if any.
const MAX_ANCHORS: usize = 10_000;

/// The most bytes the names of a document's anchors may add up to.
const MAX_ANCHOR_NAME_BYTES: usize = 1 << 20;

#[derive(Debug, serde::Deserialize)]
#[serde(deny_unknown_fields)]
struct Request {
    updates: Vec<Update>,
}

#[derive(Debug, serde::Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Update {
    /// The path as the user wrote it, for error messages.
    pub key: String,
    /// One mapping key, or sequence index, per step from the root.
    pub path: Vec<String>,
    /// The text that replaces the scalar.
    pub value: String,
}

/// Applies the updates in `updates_json` to the document on stdin, and writes
/// the result to stdout.
pub fn run(updates_json: &str) -> Result<(), String> {
    let request: Request =
        serde_json::from_str(updates_json).map_err(|e| format!("error decoding updates: {e}"))?;
    // Standard input is read twice, so it is used as the file it must be,
    // rather than through io::Stdin, which cannot seek. Standard output is
    // written through a BufWriter of our own rather than io::Stdout, which
    // flushes every line.
    let mut input = io::stdin()
        .as_fd()
        .try_clone_to_owned()
        .map(File::from)
        .map_err(|e| format!("error opening standard input: {e}"))?;
    let output = io::stdout()
        .as_fd()
        .try_clone_to_owned()
        .map(File::from)
        .map_err(|e| format!("error opening standard output: {e}"))?;
    update(&mut input, output, &request.updates)
}

/// Writes the document in `input` to `output`, with `updates` applied.
pub fn update<R: Read + Seek, W: Write>(
    input: &mut R,
    output: W,
    updates: &[Update],
) -> Result<(), String> {
    let rewind_err = |e: io::Error| format!("error rewinding input: {e}");
    let start = input.stream_position().map_err(rewind_err)?;
    let targets = find_targets(BufReader::new(&mut *input), updates)?;
    input.seek(SeekFrom::Start(start)).map_err(rewind_err)?;
    rewrite(BufReader::new(input), output, updates, targets)
}

/// Where an update's old value lies, in characters from the start of the
/// input.
#[derive(Clone, Debug)]
struct Target {
    /// Where the scalar's node starts: its first property, an anchor or tag,
    /// if it has any, and otherwise its content.
    start: usize,
    /// Just past the end of the scalar.
    end: usize,
    /// For a block scalar, where its header ends.
    header_end: Option<usize>,
    update: usize,
}

/// What walking the document found at an update's path.
#[derive(Clone, Debug)]
enum Outcome {
    /// A scalar, where the update's target is.
    Scalar(Target),
    NotScalar,
    NotFound,
    /// A step into a sequence that is not an integer, with the error
    /// strconv.Atoi gives for it.
    BadIndex(String),
    /// A step into a sequence past its end, or before its start.
    IndexOutOfRange(String),
}

fn find_targets<R: BufRead>(input: R, updates: &[Update]) -> Result<Vec<Target>, String> {
    let options = granit_parser::options! {
        emit_anchor_events: true,
        emit_comments: false,
    };
    let mut finder = Finder {
        parser: Parser::new_from_fallible_iter_with_options(Utf8Chars::new(input), options),
        updates,
        outcomes: vec![None; updates.len()],
        anchors: 0,
        anchor_name_bytes: 0,
    };
    finder
        .document()
        .map_err(|e| format!("error unmarshaling input: {e}"))?;
    let mut targets = Vec::with_capacity(updates.len());
    for (update, outcome) in updates.iter().zip(finder.outcomes) {
        let message = match outcome {
            Some(Outcome::Scalar(target)) => {
                targets.push(target);
                continue;
            }
            Some(Outcome::NotScalar) => "key path does not address a scalar node".to_owned(),
            // An update whose path the walk never reached was not found: the
            // input holds no document.
            Some(Outcome::NotFound) | None => "key path not found".to_owned(),
            Some(Outcome::BadIndex(e) | Outcome::IndexOutOfRange(e)) => e,
        };
        return Err(format!("error finding key {}: {message}", update.key));
    }
    Ok(targets)
}

type EventParser<R> = Parser<'static, FallibleBufferedInput<Utf8Chars<R>>>;

/// Walks the first document's events, following the paths of the updates.
/// Only the nodes on some update's path are walked; the rest are skipped.
struct Finder<'u, R: BufRead> {
    parser: EventParser<R>,
    updates: &'u [Update],
    outcomes: Vec<Option<Outcome>>,
    anchors: usize,
    anchor_name_bytes: usize,
}

impl<R: BufRead> Finder<'_, R> {
    fn next(&mut self) -> Result<(Event<'static>, Span), String> {
        let (event, span) = self
            .parser
            .next_event()
            .ok_or("input ended before the document did")?
            .map_err(|e| e.to_string())?;
        if let Event::Anchor { name, .. } = &event {
            self.anchors += 1;
            self.anchor_name_bytes += name.len();
            if self.anchors > MAX_ANCHORS {
                return Err(format!("document has more than {MAX_ANCHORS} anchors"));
            }
            if self.anchor_name_bytes > MAX_ANCHOR_NAME_BYTES {
                return Err(format!(
                    "names of the document's anchors exceed {MAX_ANCHOR_NAME_BYTES} bytes"
                ));
            }
        }
        Ok((event, span))
    }

    /// Reads the first document. Like yaml.v3, it neither reads nor checks the
    /// documents after it.
    fn document(&mut self) -> Result<(), String> {
        self.next()?; // StreamStart
        let (event, _) = self.next()?;
        if matches!(event, Event::StreamEnd { .. }) {
            return Ok(());
        }
        let (root, span) = self.next()?;
        let all: Vec<usize> = (0..self.updates.len()).collect();
        self.walk(root, &span, &all, 0, false)?;
        self.next()?; // DocumentEnd, which checks what follows the root
        Ok(())
    }

    /// Consumes the Anchor event of the node just read, if it has one, and
    /// returns where it starts.
    fn anchor(&mut self) -> Result<Option<usize>, String> {
        if !matches!(self.parser.peek(), Some(Ok((Event::Anchor { .. }, _)))) {
            return Ok(None);
        }
        let (_, span) = self.next()?;
        Ok(Some(span.start.index()))
    }

    /// Returns where yaml.v3 places the node whose event was just read, as a
    /// character index: where its first property, an anchor or tag, starts,
    /// or if it has none, where its content starts. For a block scalar, that
    /// is its `|` or `>` header. For an omitted value of a mapping, it is
    /// right after the `:`, which is where the parser places it.
    fn node_start(
        &mut self,
        event: &Event,
        span: &Span,
        mapping_value: bool,
    ) -> Result<usize, String> {
        let tag = span.tag_start.map(|m| m.index());
        let properties = match (tag, self.anchor()?) {
            (Some(t), Some(a)) => Some(t.min(a)),
            (t, a) => t.or(a),
        };
        if let Some(start) = properties {
            return Ok(start);
        }
        let start = span.start.index();
        let Event::Scalar { style, .. } = event else {
            return Ok(start);
        };
        if let Some(header) = style.block_syntax().and_then(|s| s.header_char_range(span)) {
            return Ok(header.start);
        }
        if style.is_omitted() && mapping_value {
            return Ok(start + 1);
        }
        Ok(start)
    }

    /// Walks the node whose event was just read, which lies at the first
    /// `depth` steps of the paths of `active`.
    fn walk(
        &mut self,
        event: Event<'static>,
        span: &Span,
        active: &[usize],
        depth: usize,
        mapping_value: bool,
    ) -> Result<(), String> {
        let start = self.node_start(&event, span, mapping_value)?;
        // The end of the span is past the scalar's last character, or for a
        // block scalar, past the line break that ends it. An omitted value's
        // span is empty, and may lie just before where it is placed.
        let end = span.end.index().max(start);
        let header_end = match &event {
            Event::Scalar { style, .. } => style
                .block_syntax()
                .and_then(|s| s.header_char_range(span))
                .map(|h| h.end),
            _ => None,
        };
        let mut keys = Vec::new();
        let mut indices = Vec::new();
        for &u in active {
            let path = &self.updates[u].path;
            let outcome = match (&event, path.get(depth)) {
                (Event::Scalar { .. }, None) => Outcome::Scalar(Target {
                    start,
                    end,
                    header_end,
                    update: u,
                }),
                (_, None) => Outcome::NotScalar,
                (Event::MappingStart { .. }, Some(_)) => {
                    keys.push(u);
                    continue;
                }
                (Event::SequenceStart { .. }, Some(step)) => match parse_index(step) {
                    Ok(i) => {
                        indices.push((u, i));
                        continue;
                    }
                    Err(outcome) => outcome,
                },
                // Like yaml.v3's node tree, aliases are not followed.
                _ => Outcome::NotFound,
            };
            self.outcomes[u] = Some(outcome);
        }
        match event {
            Event::MappingStart { .. } if !keys.is_empty() => self.mapping(&keys, depth),
            Event::SequenceStart { .. } if !indices.is_empty() => self.sequence(&indices, depth),
            _ => self.skip_rest(&event),
        }
    }

    /// Walks the entries of the mapping just started, for the updates in
    /// `active`, whose next step is a key.
    fn mapping(&mut self, active: &[usize], depth: usize) -> Result<(), String> {
        // The keys that led somewhere. As in yaml.v3, the first entry with a
        // key wins over those after it.
        let mut taken: Vec<Cow<str>> = Vec::new();
        loop {
            let (key_event, _) = self.next()?;
            if matches!(key_event, Event::MappingEnd { .. }) {
                break;
            }
            let mut next = Vec::new();
            if let Event::Scalar { value, .. } = &key_event
                && !taken.contains(value)
            {
                next.extend(
                    active
                        .iter()
                        .copied()
                        .filter(|&u| self.updates[u].path[depth] == *value),
                );
                if !next.is_empty() {
                    taken.push(value.clone());
                }
            }
            self.anchor()?;
            self.skip_rest(&key_event)?;
            let (value_event, value_span) = self.next()?;
            if next.is_empty() {
                self.anchor()?;
                self.skip_rest(&value_event)?;
            } else {
                self.walk(value_event, &value_span, &next, depth + 1, true)?;
            }
        }
        for &u in active {
            self.outcomes[u].get_or_insert(Outcome::NotFound);
        }
        Ok(())
    }

    /// Walks the items of the sequence just started, for the updates in
    /// `active`, whose next step is the index paired with each.
    fn sequence(&mut self, active: &[(usize, usize)], depth: usize) -> Result<(), String> {
        let mut index = 0;
        loop {
            let (event, span) = self.next()?;
            if matches!(event, Event::SequenceEnd { .. }) {
                break;
            }
            let next: Vec<usize> = active
                .iter()
                .filter(|&&(_, i)| i == index)
                .map(|&(u, _)| u)
                .collect();
            if next.is_empty() {
                self.anchor()?;
                self.skip_rest(&event)?;
            } else {
                self.walk(event, &span, &next, depth + 1, false)?;
            }
            index += 1;
        }
        for &(u, i) in active {
            self.outcomes[u].get_or_insert_with(|| {
                Outcome::IndexOutOfRange(format!("sequence index {i} out of range"))
            });
        }
        Ok(())
    }

    /// Skips the rest of the node whose event was just read: everything up to
    /// the end of a collection, and nothing for a scalar or alias.
    fn skip_rest(&mut self, event: &Event) -> Result<(), String> {
        if !matches!(
            event,
            Event::MappingStart { .. } | Event::SequenceStart { .. }
        ) {
            return Ok(());
        }
        let mut open = 1_usize;
        while open > 0 {
            match self.next()?.0 {
                Event::MappingStart { .. } | Event::SequenceStart { .. } => open += 1,
                Event::MappingEnd { .. } | Event::SequenceEnd { .. } => open -= 1,
                _ => {}
            }
        }
        Ok(())
    }
}

/// Reads a step into a sequence as strconv.Atoi does.
fn parse_index(step: &str) -> Result<usize, Outcome> {
    match step.parse::<i64>() {
        Ok(i) => usize::try_from(i)
            .map_err(|_| Outcome::IndexOutOfRange(format!("sequence index {i} out of range"))),
        Err(e) => {
            let reason = match e.kind() {
                std::num::IntErrorKind::PosOverflow | std::num::IntErrorKind::NegOverflow => {
                    "value out of range"
                }
                _ => "invalid syntax",
            };
            Err(Outcome::BadIndex(format!(
                "strconv.Atoi: parsing {step:?}: {reason}"
            )))
        }
    }
}

/// Rewrites the input a line at a time, replacing each target's old value
/// with its update's value.
///
/// An old value runs from where its node starts to where its scalar ends. What
/// follows it on the line where it ends, such as a comment or the rest of a
/// flow collection, is kept, and when that is not the line where it starts,
/// joined to that line, as the lines in between are dropped. A block scalar
/// ends with a line break, which is kept. Its header shares its line with
/// nothing but a comment, if anything, which is kept too. And blank lines that
/// end it are kept, as they read as separating it from what follows rather than
/// as part of it, though emptied of whitespace: a blank line is only known to
/// end the scalar once a line that is not blank, or the end of the scalar, is
/// read, and blank lines are counted rather than held until then.
fn rewrite<R: BufRead, W: Write>(
    mut input: R,
    output: W,
    updates: &[Update],
    mut targets: Vec<Target>,
) -> Result<(), String> {
    let write_err = |e: io::Error| format!("error writing output: {e}");
    // Of several updates to one scalar, the last one given wins. Those to
    // different scalars cannot overlap.
    targets.sort_by_key(|t| (t.start, std::cmp::Reverse(t.update)));
    targets.dedup_by_key(|t| t.start);
    let mut targets = targets.into_iter().peekable();
    let mut out = BufWriter::new(output);
    let mut line = Vec::new();
    // The character index of the next line's first character.
    let mut next_line_start = 0;
    // The old value that started on a line before this one and has yet to
    // end, if any.
    let mut open: Option<OpenValue> = None;
    loop {
        line.clear();
        let n = input
            .by_ref()
            .take(MAX_LINE_BYTES as u64 + 1)
            .read_until(b'\n', &mut line)
            .map_err(|e| format!("error reading input: {e}"))?;
        if n == 0 {
            break;
        }
        let line_start = next_line_start;
        let (text, line_end) = match line.strip_suffix(b"\n") {
            Some(text) => (text, line_start + char_count(&line)),
            // The last line, when it has no line feed, also holds an omitted
            // value placed just past its end.
            None => (line.as_slice(), usize::MAX),
        };
        next_line_start = line_end;
        if text.len() >= MAX_LINE_BYTES {
            return Err(format!(
                "error scanning input bytes: line is {MAX_LINE_BYTES} bytes or longer"
            ));
        }
        let text = text.strip_suffix(b"\r").unwrap_or(text);
        // Where in the text to copy from next.
        let mut copy_from = 0;
        if let Some(value) = &mut open {
            if value.end <= line_start {
                // It ended with the line break before this line.
                value.close(&mut out).map_err(write_err)?;
                open = None;
            } else if value.end >= line_end {
                // The line, with its line break, is part of it.
                if text.iter().all(|&b| b == b' ' || b == b'\t') {
                    value.blank_lines += 1;
                } else {
                    value.blank_lines = 0;
                }
                continue;
            } else {
                copy_from = value_end(text, value.end - line_start, true);
                open = None;
            }
        }
        while let Some(t) = targets.next_if(|t| t.start < line_end) {
            let start = byte_offset(text, t.start - line_start);
            out.write_all(&text[copy_from..start]).map_err(write_err)?;
            // An omitted value has nothing between it and the indicator
            // before it, which, followed by the new value, would read as part
            // of a plain scalar.
            if text[..start].ends_with(b":") || text[..start].ends_with(b"-") {
                out.write_all(b" ").map_err(write_err)?;
            }
            out.write_all(updates[t.update].value.as_bytes())
                .map_err(write_err)?;
            let header_end = t.header_end.map(|h| byte_offset(text, h - line_start));
            if t.end < line_end {
                let end = value_end(text, t.end - line_start, t.end > t.start);
                copy_from = end.max(header_end.unwrap_or(0));
            } else {
                if let Some(h) = header_end {
                    out.write_all(&text[h..]).map_err(write_err)?;
                }
                open = Some(OpenValue {
                    end: t.end,
                    blank_lines: 0,
                });
                // Nothing else starts on this line.
                break;
            }
        }
        if open.is_none() {
            out.write_all(&text[copy_from..]).map_err(write_err)?;
            out.write_all(b"\n").map_err(write_err)?;
        }
    }
    if let Some(value) = open {
        value.close(&mut out).map_err(write_err)?;
    }
    out.flush().map_err(write_err)
}

/// An old value that runs on past the line where it starts.
struct OpenValue {
    /// The character index just past its end.
    end: usize,
    /// The number of blank lines read since its last line that is not blank.
    blank_lines: usize,
}

impl OpenValue {
    /// Ends the line where the value started, for a value that ends with a
    /// line break, and writes the blank lines that ended it.
    fn close<W: Write>(&self, out: &mut W) -> io::Result<()> {
        for _ in 0..=self.blank_lines {
            out.write_all(b"\n")?;
        }
        Ok(())
    }
}

/// Returns the byte offset in a line's text where an old value that ends
/// at character `index` of it ends. A block scalar ends after a line break,
/// which, when it is a carriage return without a line feed, is within the
/// line. It is kept, as it separates the new value from what follows.
fn value_end(text: &[u8], index: usize, nonempty: bool) -> usize {
    let end = byte_offset(text, index);
    if nonempty && end > 0 && text[end - 1] == b'\r' {
        end - 1
    } else {
        end
    }
}

fn is_utf8_continuation(b: u8) -> bool {
    b & 0xc0 == 0x80
}

/// Counts the characters in UTF-8 text. Text after the first document, which
/// is not decoded, may not be UTF-8, but holds no targets, so a count that is
/// off there does not matter.
fn char_count(text: &[u8]) -> usize {
    text.iter().filter(|&&b| !is_utf8_continuation(b)).count()
}

/// Returns the byte offset in UTF-8 text of the character at `index`, or the
/// length of the text if it has no such character.
fn byte_offset(text: &[u8], index: usize) -> usize {
    text.iter()
        .enumerate()
        .filter(|&(_, &b)| !is_utf8_continuation(b))
        .nth(index)
        .map_or(text.len(), |(i, _)| i)
}

/// Decodes UTF-8 from a reader into characters for the parser, which counts
/// the characters it reads into the indices of the events' spans.
struct Utf8Chars<R> {
    input: R,
    failed: bool,
}

impl<R: BufRead> Utf8Chars<R> {
    fn new(input: R) -> Self {
        Self {
            input,
            failed: false,
        }
    }

    fn read_byte(&mut self) -> Result<Option<u8>, ErrorKind> {
        loop {
            match self.input.fill_buf() {
                Ok([]) => return Ok(None),
                Ok(&[b, ..]) => {
                    self.input.consume(1);
                    return Ok(Some(b));
                }
                Err(e) if e.kind() == io::ErrorKind::Interrupted => {}
                Err(e) => {
                    return Err(ErrorKind::InputIo {
                        error: InputIoError::from_io(e),
                    });
                }
            }
        }
    }

    fn read_char(&mut self) -> Result<Option<char>, ErrorKind> {
        let invalid = || ErrorKind::InputDecoding {
            message: "input is not valid UTF-8".to_owned(),
        };
        let Some(first) = self.read_byte()? else {
            return Ok(None);
        };
        let len = match first {
            0x00..=0x7f => return Ok(Some(char::from(first))),
            0xc2..=0xdf => 2,
            0xe0..=0xef => 3,
            0xf0..=0xf4 => 4,
            _ => return Err(invalid()),
        };
        let mut bytes = [first, 0, 0, 0];
        for b in &mut bytes[1..len] {
            *b = self.read_byte()?.ok_or_else(invalid)?;
        }
        std::str::from_utf8(&bytes[..len])
            .ok()
            .and_then(|s| s.chars().next())
            .map(Some)
            .ok_or_else(invalid)
    }
}

impl<R: BufRead> Iterator for Utf8Chars<R> {
    type Item = Result<char, ErrorKind>;

    fn next(&mut self) -> Option<Self::Item> {
        if self.failed {
            return None;
        }
        let result = self.read_char().transpose();
        self.failed = matches!(result, Some(Err(_)));
        result
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    use std::io::Cursor;

    /// Applies updates given as (key, value) pairs, with keys split on dots.
    fn apply(input: &str, updates: &[(&str, &str)]) -> Result<String, String> {
        apply_bytes(input.as_bytes(), updates)
    }

    fn apply_bytes(input: &[u8], updates: &[(&str, &str)]) -> Result<String, String> {
        let updates: Vec<Update> = updates
            .iter()
            .map(|&(key, value)| Update {
                key: key.to_owned(),
                path: key.split('.').map(str::to_owned).collect(),
                value: value.to_owned(),
            })
            .collect();
        let mut out = Vec::new();
        update(&mut Cursor::new(input), &mut out, &updates)?;
        Ok(String::from_utf8(out).unwrap())
    }

    // The cases of TestSetValuesInBytes and TestFindScalarNode in pkg/yaml.

    #[test]
    fn invalid_yaml() {
        let input = "\ncharacters:\n- name: Anakin\n\taffiliation: Light side\n";
        let err = apply(input, &[]).unwrap_err();
        assert!(err.starts_with("error unmarshaling input: "), "{err}");
    }

    #[test]
    fn values_are_written_as_given() {
        let input = "\ncharacters:\n- name: Arthur Dent\n  answer: idk\n";
        assert_eq!(
            apply(input, &[("characters.0.answer", "42")]).unwrap(),
            "\ncharacters:\n- name: Arthur Dent\n  answer: 42\n"
        );
        assert_eq!(
            apply(input, &[("characters.0.answer", "\"42\"")]).unwrap(),
            "\ncharacters:\n- name: Arthur Dent\n  answer: \"42\"\n"
        );
    }

    #[test]
    fn success() {
        let input = "\ncharacters:\n- name: Anakin\n  affiliation: Light side\n";
        assert_eq!(
            apply(input, &[("characters.0.affiliation", "Dark side")]).unwrap(),
            "\ncharacters:\n- name: Anakin\n  affiliation: Dark side\n"
        );
    }

    #[test]
    fn really_long_lines_still_work() {
        let long = format!(
            "  temptation: \"{}\"\n",
            "Did you ever hear the tragedy? ".repeat(30_000)
        );
        let input = format!("\ncharacters:\n- name: Anakin\n  affiliation: Light side\n{long}");
        assert_eq!(
            apply(&input, &[("characters.0.affiliation", "Dark side")]).unwrap(),
            format!("\ncharacters:\n- name: Anakin\n  affiliation: Dark side\n{long}")
        );
    }

    #[test]
    fn find_scalar_node() {
        let input = "\ncharacters:\n  rebels:\n  - name: Skywalker\n";
        assert_eq!(
            apply(input, &[("characters.imperials", "x")]).unwrap_err(),
            "error finding key characters.imperials: key path not found"
        );
        assert_eq!(
            apply(input, &[("characters.rebels.first.name", "x")]).unwrap_err(),
            "error finding key characters.rebels.first.name: \
             strconv.Atoi: parsing \"first\": invalid syntax"
        );
        assert_eq!(
            apply(input, &[("characters.rebels", "x")]).unwrap_err(),
            "error finding key characters.rebels: key path does not address a scalar node"
        );
        assert_eq!(
            apply(input, &[("characters.rebels.0.name", "Organa")]).unwrap(),
            "\ncharacters:\n  rebels:\n  - name: Organa\n"
        );
    }

    // Cases beyond those, with what SetValuesInBytes returns for them.

    #[test]
    fn properties_start_the_node() {
        // yaml.v3 places a node with an anchor or a tag where the first of
        // them starts, so the anchor or tag is replaced with the old value.
        let input = "a: &x val # c\nb: *x\nc: !!str 5\nd: !!str &y 6  # c\ne: &z !!str 7\n\
                     f: &w\n  val # c\n";
        assert_eq!(
            apply(
                input,
                &[("a", "1"), ("c", "2"), ("d", "3"), ("e", "4"), ("f", "5")]
            )
            .unwrap(),
            "a: 1 # c\nb: *x\nc: 2\nd: 3  # c\ne: 4\nf: 5 # c\n"
        );
    }

    #[test]
    fn block_scalars_are_replaced_whole() {
        // A block scalar starts at its header, and ends with the line break
        // of its last line. A comment after its header is kept.
        let input = "a: |\n  text\nb: >-   # c\n\n    more\nc: |2\n   x\n  # in c\n\
                     d: !!str &x |\n  y\n# after d\ne: 1\n";
        assert_eq!(
            apply(input, &[("a", "1"), ("b", "2"), ("c", "3"), ("d", "4")]).unwrap(),
            "a: 1\nb: 2   # c\nc: 3\nd: 4\n# after d\ne: 1\n"
        );
    }

    #[test]
    fn blank_lines_that_end_a_block_scalar_are_kept() {
        let input = "a: |\n  x\n\n  y\n  \n\nb: |+\n  z\n\n";
        assert_eq!(
            apply(input, &[("a", "1"), ("b", "2")]).unwrap(),
            "a: 1\n\n\nb: 2\n\n"
        );
        assert_eq!(apply("a: |\n  x", &[("a", "1")]).unwrap(), "a: 1\n");
        assert_eq!(
            apply("a: |  # c\n  x\n", &[("a", "1")]).unwrap(),
            "a: 1  # c\n"
        );
    }

    #[test]
    fn omitted_values() {
        let input = "key:\nspace: \ncomment:   # c\ntagged: !!str\nseq:\n- x\n-\n- z\n\
                     flow: {a: , b: 1}\nlast:";
        assert_eq!(
            apply(
                input,
                &[
                    ("key", "1"),
                    ("space", "2"),
                    ("comment", "3"),
                    ("tagged", "4"),
                    ("seq.1", "5"),
                    ("flow.a", "6"),
                    ("last", "7")
                ]
            )
            .unwrap(),
            "key: 1\nspace: 2 \ncomment: 3   # c\ntagged: 4\nseq:\n- x\n- 5\n- z\n\
             flow: {a: 6 , b: 1}\nlast: 7\n"
        );
    }

    #[test]
    fn what_follows_the_old_value_is_kept() {
        assert_eq!(
            apply(
                "image:\n    tag: v1.0.0 # pinned by release bot\n",
                &[("image.tag", "v2.0.0")]
            )
            .unwrap(),
            "image:\n    tag: v2.0.0 # pinned by release bot\n"
        );
        assert_eq!(
            apply("replicas: 3   # will be updated\n", &[("replicas", "5")]).unwrap(),
            "replicas: 5   # will be updated\n"
        );
        assert_eq!(
            apply("flow: {a: 1, b: 2}  # c\n", &[("flow.a", "9")]).unwrap(),
            "flow: {a: 9, b: 2}  # c\n"
        );
        assert_eq!(apply("a: x  \n", &[("a", "y")]).unwrap(), "a: y  \n");
    }

    #[test]
    fn quoted_values_end_at_their_closing_quote() {
        assert_eq!(
            apply("tag: \"v1\" # x\n", &[("tag", "v2")]).unwrap(),
            "tag: v2 # x\n"
        );
        assert_eq!(
            apply("tag: 'it''s' # x\n", &[("tag", "\"v2\"")]).unwrap(),
            "tag: \"v2\" # x\n"
        );
        assert_eq!(
            apply("tag: \"a\\\"b\"  # x\n", &[("tag", "v2")]).unwrap(),
            "tag: v2  # x\n"
        );
    }

    #[test]
    fn values_over_several_lines_are_replaced_whole() {
        assert_eq!(
            apply("a: one\n\n  two # c\nb: c\n", &[("a", "new")]).unwrap(),
            "a: new # c\nb: c\n"
        );
        assert_eq!(
            apply("a: \"one\n  two\"  # c\nb: c\n", &[("a", "new")]).unwrap(),
            "a: new  # c\nb: c\n"
        );
        assert_eq!(
            apply("a: {k: \"x\n  y\", b: 2}\n", &[("a.k", "1"), ("a.b", "3")]).unwrap(),
            "a: {k: 1, b: 3}\n"
        );
        assert_eq!(apply("a: 'x\n  y'", &[("a", "new")]).unwrap(), "a: new\n");
    }

    #[test]
    fn lines_end_in_a_line_feed() {
        assert_eq!(
            apply("a: b\r\nc: d\r\n", &[("c", "new")]).unwrap(),
            "a: b\nc: new\n"
        );
        assert_eq!(
            apply(
                "a: b # c\r\nd: |\r\n  x\r\n\r\ne: \"f\r\n  g\" # h\r\n",
                &[("a", "1"), ("d", "2"), ("e", "3")]
            )
            .unwrap(),
            "a: 1 # c\nd: 2\n\ne: 3 # h\n"
        );
        assert_eq!(apply("a: b\r\nc: d\r\n", &[]).unwrap(), "a: b\nc: d\n");
        assert_eq!(
            apply("key:\r\nb: 1\r\n", &[("key", "new")]).unwrap(),
            "key: new\nb: 1\n"
        );
        assert_eq!(
            apply("a: b\nc: d", &[("c", "new")]).unwrap(),
            "a: b\nc: new\n"
        );
        assert_eq!(
            apply("a: b\nc: d", &[("a", "new")]).unwrap(),
            "a: new\nc: d\n"
        );
        assert_eq!(
            apply("a: b\nc: d # e", &[("c", "new")]).unwrap(),
            "a: b\nc: new # e\n"
        );
    }

    #[test]
    fn first_of_duplicate_keys_wins() {
        assert_eq!(
            apply("a: 1\nb: 2\na: 3\n", &[("a", "new")]).unwrap(),
            "a: new\nb: 2\na: 3\n"
        );
        assert_eq!(
            apply("a:\n  x: 1\na:\n  y: 2\n", &[("a.y", "new")]).unwrap_err(),
            "error finding key a.y: key path not found"
        );
    }

    #[test]
    fn aliases_are_not_followed() {
        assert_eq!(
            apply("a: &x 1\nb: *x\n", &[("b", "new")]).unwrap_err(),
            "error finding key b: key path does not address a scalar node"
        );
        assert_eq!(
            apply("a: &x\n  c: 1\nb: *x\n", &[("b.c", "new")]).unwrap_err(),
            "error finding key b.c: key path not found"
        );
        let input = "base: &b\n  x: 1\nd:\n  <<: *b\n  y: 2\n";
        assert_eq!(
            apply(input, &[("d.x", "new")]).unwrap_err(),
            "error finding key d.x: key path not found"
        );
        assert_eq!(
            apply(input, &[("d.y", "new"), ("base.x", "X")]).unwrap(),
            "base: &b\n  x: X\nd:\n  <<: *b\n  y: new\n"
        );
    }

    #[test]
    fn every_update_to_a_line_is_applied() {
        assert_eq!(
            apply(
                "a: {b: 1, c: 'x', d: 2} # e\n",
                &[("a.c", "C"), ("a.b", "B"), ("a.d", "D")]
            )
            .unwrap(),
            "a: {b: B, c: C, d: D} # e\n"
        );
        assert_eq!(
            apply("a: [1, 2, 3]\n", &[("a.2", "z"), ("a.0", "x")]).unwrap(),
            "a: [x, 2, z]\n"
        );
    }

    #[test]
    fn space_only_after_an_indicator() {
        assert_eq!(apply("a: [1,2]\n", &[("a.1", "x")]).unwrap(), "a: [1,x]\n");
        assert_eq!(apply("{\"a\":1}\n", &[("a", "x")]).unwrap(), "{\"a\": x}\n");
        assert_eq!(apply("a:\tb\n", &[("a", "x")]).unwrap(), "a:\tx\n");
        assert_eq!(apply("v # c\n", &[] as &[(&str, &str)]).unwrap(), "v # c\n");
        assert_eq!(apply("- a\n-\n", &[("1", "x")]).unwrap(), "- a\n- x\n");
    }

    #[test]
    fn last_update_to_a_scalar_wins() {
        assert_eq!(
            apply(
                "a: [1, 2] # c\n",
                &[("a.1", "x"), ("a.01", "y"), ("a.0", "z")]
            )
            .unwrap(),
            "a: [z, y] # c\n"
        );
        assert_eq!(
            apply("a: 1\n", &[("a", "y"), ("a", "x")]).unwrap(),
            "a: x\n"
        );
    }

    #[test]
    fn flow_collections() {
        assert_eq!(
            apply("a: {b: c}\n", &[("a.b", "new")]).unwrap(),
            "a: {b: new}\n"
        );
        assert_eq!(
            apply("a: [x, y, z]\n", &[("a.1", "new")]).unwrap(),
            "a: [x, new, z]\n"
        );
        assert_eq!(
            apply("a: [x,y]\n", &[("a.1", "new")]).unwrap(),
            "a: [x,new]\n"
        );
        assert_eq!(
            apply("a: {\n  b: c,\n  d: e\n}\n", &[("a.d", "new")]).unwrap(),
            "a: {\n  b: c,\n  d: new\n}\n"
        );
        assert_eq!(
            apply("{\"a\": [1, 2]}", &[("a.1", "new")]).unwrap(),
            "{\"a\": [1, new]}\n"
        );
    }

    #[test]
    fn value_on_the_line_after_its_key() {
        assert_eq!(
            apply("a:\n  b # c\nc: d\n", &[("a", "new")]).unwrap(),
            "a:\n  new # c\nc: d\n"
        );
        assert_eq!(
            apply("a: &x\n  b\nc: d\n", &[("a", "new")]).unwrap(),
            "a: new\nc: d\n"
        );
    }

    #[test]
    fn sequence_indices() {
        assert_eq!(
            apply("a: [1, 2]\n", &[("a.+1", "new")]).unwrap(),
            "a: [1, new]\n"
        );
        assert_eq!(
            apply("a: [1, 2]\n", &[("a.01", "new")]).unwrap(),
            "a: [1, new]\n"
        );
        assert_eq!(
            apply("a: [1]\n", &[("a.99999999999999999999", "new")]).unwrap_err(),
            "error finding key a.99999999999999999999: \
             strconv.Atoi: parsing \"99999999999999999999\": value out of range"
        );
        // SetValuesInBytes panics on these two.
        assert_eq!(
            apply("a: [1]\n", &[("a.5", "new")]).unwrap_err(),
            "error finding key a.5: sequence index 5 out of range"
        );
        assert_eq!(
            apply("a: [1]\n", &[("a.-1", "new")]).unwrap_err(),
            "error finding key a.-1: sequence index -1 out of range"
        );
    }

    #[test]
    fn errors_follow_the_order_of_updates() {
        assert_eq!(
            apply("a: 1\n", &[("b", "x"), ("a.c", "y")]).unwrap_err(),
            "error finding key b: key path not found"
        );
    }

    #[test]
    fn only_the_first_document_is_read() {
        assert_eq!(
            apply("a: 1\n---\nb: [\n", &[("a", "new")]).unwrap(),
            "a: new\n---\nb: [\n"
        );
        assert_eq!(
            apply("a: 1\n...\n]]]\n", &[("a", "new")]).unwrap(),
            "a: new\n...\n]]]\n"
        );
        assert_eq!(
            apply("a: 1\n---\nb: 2\n", &[("b", "new")]).unwrap_err(),
            "error finding key b: key path not found"
        );
        assert!(
            apply("a: 1\n]\n", &[("a", "new")])
                .unwrap_err()
                .starts_with("error unmarshaling input")
        );
    }

    #[test]
    fn no_document() {
        for input in ["", "# comment\n"] {
            assert_eq!(
                apply(input, &[("a", "new")]).unwrap_err(),
                "error finding key a: key path not found"
            );
            assert_eq!(apply(input, &[]).unwrap(), input);
        }
    }

    #[test]
    fn non_ascii_text_before_the_scalar() {
        // SetValuesInBytes cuts this line at the fourth byte, in the middle of
        // the second character, since yaml.v3 counts columns in characters.
        assert_eq!(
            apply("日本: 語\nx: 語\n", &[("日本", "new"), ("x", "y")]).unwrap(),
            "日本: new\nx: y\n"
        );
        assert_eq!(
            apply("- é\n- x\n", &[("1", "new")]).unwrap(),
            "- é\n- new\n"
        );
    }

    #[test]
    fn non_ascii_text_around_the_scalar() {
        assert_eq!(
            apply("日本: 語語 # é\n", &[("日本", "新")]).unwrap(),
            "日本: 新 # é\n"
        );
        assert_eq!(
            apply("x: {é: \"ü\", ö: 2} # ß\n", &[("x.é", "1"), ("x.ö", "語")]).unwrap(),
            "x: {é: 1, ö: 語} # ß\n"
        );
        assert_eq!(
            apply("a: |\n  語\n  é\nb: ü # ö\n", &[("a", "1"), ("b", "2")]).unwrap(),
            "a: 1\nb: 2 # ö\n"
        );
    }

    #[test]
    fn byte_order_mark_is_kept() {
        assert_eq!(
            apply("\u{feff}a: b\n", &[("a", "new")]).unwrap(),
            "\u{feff}a: new\n"
        );
        assert_eq!(
            apply("\u{feff}a: b # c\n", &[("a", "new")]).unwrap(),
            "\u{feff}a: new # c\n"
        );
    }

    #[test]
    fn carriage_return_without_line_feed() {
        assert_eq!(
            apply("a: 1\rb: 2\n", &[("b", "new")]).unwrap(),
            "a: 1\rb: new\n"
        );
        assert_eq!(
            apply("a: 1 # c\rb: 2\n", &[("a", "new")]).unwrap(),
            "a: new # c\rb: 2\n"
        );
        // A block scalar ends with its line break, which is kept.
        assert_eq!(
            apply("a: |\r  x\rb: 2\n", &[("a", "new")]).unwrap(),
            "a: new\rb: 2\n"
        );
    }

    #[test]
    fn line_of_1_mib() {
        let longest = "x".repeat(MAX_LINE_BYTES - 1);
        for input in [format!("{longest}\n"), longest.clone()] {
            assert_eq!(apply(&input, &[]).unwrap(), format!("{longest}\n"));
        }
        for input in [format!("{longest}x\n"), format!("{longest}x")] {
            assert!(
                apply(&input, &[])
                    .unwrap_err()
                    .contains("1048576 bytes or longer")
            );
        }
    }

    #[test]
    fn not_utf8() {
        assert!(
            apply_bytes(b"a: \xff\n", &[("a", "new")])
                .unwrap_err()
                .contains("UTF-8")
        );
    }

    #[test]
    fn too_many_anchors() {
        let input: String = (0..=MAX_ANCHORS)
            .map(|i| format!("k{i}: &a{i} v\n"))
            .collect();
        assert!(
            apply(&input, &[("k0", "new")])
                .unwrap_err()
                .contains("anchors")
        );
    }

    #[test]
    fn anchor_names_too_long() {
        let input = format!("a: &{} v\n", "n".repeat(MAX_ANCHOR_NAME_BYTES + 1));
        assert!(
            apply(&input, &[("a", "new")])
                .unwrap_err()
                .contains("anchors")
        );
    }
}
