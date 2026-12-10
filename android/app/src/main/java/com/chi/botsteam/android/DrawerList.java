package com.chi.botsteam.android;

import android.content.Context;
import android.graphics.Color;
import android.graphics.drawable.ColorDrawable;
import android.view.View;
import android.view.ViewGroup;
import android.widget.AbsListView;
import android.widget.BaseAdapter;
import android.widget.FrameLayout;
import android.widget.ListView;

import java.util.Collections;
import java.util.List;
import java.util.function.Supplier;

/** The model contains cheap row factories. Only rows in the viewport need Android views. */
final class DrawerList extends ListView {
    private List<Supplier<View>> items = Collections.emptyList();
    private final BaseAdapter rows = new BaseAdapter() {
        @Override public int getCount() { return items.size(); }
        @Override public Supplier<View> getItem(int position) { return items.get(position); }
        @Override public long getItemId(int position) { return position; }
        @Override public View getView(int position, View recycled, ViewGroup parent) {
            Supplier<View> item = getItem(position);
            FrameLayout slot = (FrameLayout) recycled;
            if (slot == null) {
                slot = new FrameLayout(getContext());
                slot.setLayoutParams(new AbsListView.LayoutParams(-1, -2));
            }
            if (slot.getTag() != item) {
                slot.removeAllViews();
                View row = item.get();
                ViewGroup.LayoutParams layout = row.getLayoutParams();
                FrameLayout.LayoutParams params = new FrameLayout.LayoutParams(-1, -2);
                if (layout instanceof ViewGroup.MarginLayoutParams) {
                    ViewGroup.MarginLayoutParams m = (ViewGroup.MarginLayoutParams) layout;
                    params.setMargins(m.leftMargin, m.topMargin, m.rightMargin, m.bottomMargin);
                }
                slot.addView(row, params); slot.setTag(item);
            }
            return slot;
        }
    };

    DrawerList(Context context) {
        super(context);
        setDivider(null); setSelector(new ColorDrawable(Color.TRANSPARENT));
        setItemsCanFocus(true); setVerticalScrollBarEnabled(false); setAdapter(rows);
    }
    void submit(List<Supplier<View>> next) { items = next; rows.notifyDataSetChanged(); }
}
