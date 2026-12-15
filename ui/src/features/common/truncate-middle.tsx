import classNames from 'classnames';

export const TruncateMiddle = ({
  children,
  suffixLength = 3,
  className = 'max-w-[76px]',
  title
}: {
  children: string;
  suffixLength?: number;
  className?: string;
  title?: string;
}) => {
  const start = children.slice(0, Math.max(children.length - suffixLength, 0));
  const suffix = children.slice(start.length).trim();
  return (
    <div
      className={classNames('min-w-0 flex flex-shrink whitespace-nowrap', className)}
      title={title}
    >
      <div className='truncate'>{start}</div>
      <div className='flex-shrink-0'>{suffix}</div>
    </div>
  );
};
