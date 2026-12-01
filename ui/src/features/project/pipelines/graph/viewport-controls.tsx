import { faExpand, faMinus, faPlus } from '@fortawesome/free-solid-svg-icons';
import { FontAwesomeIcon } from '@fortawesome/react-fontawesome';
import { ControlButton, FitViewOptions, useReactFlow, useStore } from '@xyflow/react';

const zoomDuration = 200;
const fitDuration = 400;

type ViewportControlsProps = {
  fitViewOptions: FitViewOptions;
  onFitView: () => void;
};

// The zoom and fit buttons, in place of React Flow's own <Controls> ones,
// which move the view in one jump and take no duration. They read React
// Flow's store, so they must be rendered inside <ReactFlow>.
export const ViewportControls = (props: ViewportControlsProps) => {
  const { zoomIn, zoomOut, fitView } = useReactFlow();

  const minZoomReached = useStore((s) => s.transform[2] <= s.minZoom);
  const maxZoomReached = useStore((s) => s.transform[2] >= s.maxZoom);

  return (
    <>
      <ControlButton
        title='Zoom In'
        aria-label='Zoom In'
        disabled={maxZoomReached}
        onClick={() => zoomIn({ duration: zoomDuration })}
      >
        <FontAwesomeIcon icon={faPlus} />
      </ControlButton>
      <ControlButton
        title='Zoom Out'
        aria-label='Zoom Out'
        disabled={minZoomReached}
        onClick={() => zoomOut({ duration: zoomDuration })}
      >
        <FontAwesomeIcon icon={faMinus} />
      </ControlButton>
      <ControlButton
        title='Fit View'
        aria-label='Fit View'
        onClick={() => {
          fitView({ ...props.fitViewOptions, duration: fitDuration });
          props.onFitView();
        }}
      >
        <FontAwesomeIcon icon={faExpand} />
      </ControlButton>
    </>
  );
};
