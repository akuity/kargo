import classNames from 'classnames';
import { CSSProperties, useLayoutEffect, useRef, useState } from 'react';

import { getOverflow, getSlideDuration } from './overflow-text-utils';
import styles from './overflow-text.module.less';

type OverflowTextProps = {
  text: string;
  title?: string;
  className?: string;
  // whether hovering text too long for its box slides it to show the rest;
  // without it, the text only fades out where it is cut off
  slideOnHover?: boolean;
};

// OverflowText shows text on one line, e.g. a freight's alias or an artifact's
// subscription. If it is too long, it fades out where it is cut off, and
// hovering it slides it left to show the rest, unless slideOnHover is false.
export const OverflowText = ({
  text,
  title,
  className,
  slideOnHover = true
}: OverflowTextProps) => {
  const boxRef = useRef<HTMLSpanElement>(null);
  const textRef = useRef<HTMLSpanElement>(null);
  // how much of the text is cut off, in pixels
  const [overflow, setOverflow] = useState(0);

  useLayoutEffect(() => {
    const boxElement = boxRef.current;
    const textElement = textRef.current;
    if (!boxElement || !textElement) return;

    // The card stretches with the freightline, so measure on every resize.
    const measure = () =>
      setOverflow(
        getOverflow(
          textElement.getBoundingClientRect().width,
          boxElement.getBoundingClientRect().width
        )
      );

    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(boxElement);
    observer.observe(textElement);
    return () => observer.disconnect();
  }, []);

  const overflowing = overflow > 0;
  const slides = overflowing && slideOnHover;

  const style = slides
    ? ({
        '--overflow-shift': `-${overflow}px`,
        '--overflow-duration': `${getSlideDuration(overflow)}ms`
      } as CSSProperties)
    : undefined;

  return (
    <span
      ref={boxRef}
      className={classNames(
        styles.box,
        overflowing && styles.overflowing,
        slides && styles.slides,
        className
      )}
      style={style}
      title={title}
    >
      <span ref={textRef} className={styles.text}>
        {text}
      </span>
    </span>
  );
};
