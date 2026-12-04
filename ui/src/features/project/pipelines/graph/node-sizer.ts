export const warehouseSizer = {
  size: () => ({ width: 270, height: 100 })
};

export const repoSubscriptionSizer = {
  size: () => ({ width: 250, height: 60 })
};

export const stageSizer = {
  size: () => ({ width: 300, height: 215 })
};

// a Stage's size: a stack can show one of its Stages in its place
export const stackSizer = {
  size: () => stageSizer.size()
};
