package com.chi.botsteam.android;

import android.net.ConnectivityManager;
import android.net.Network;
import android.os.Handler;

/** All callbacks, including registration and teardown, run on the activity thread. */
final class ForegroundNetwork {
    private ConnectivityManager manager;
    private ConnectivityManager.NetworkCallback callback;

    void watch(ConnectivityManager service, Handler main, Runnable reconnect) {
        if (callback != null || service == null) return;
        try {
            // No initial callback when offline: the first onAvailable is then a real reconnect.
            Network initial = service.getActiveNetwork();
            callback = new ConnectivityManager.NetworkCallback() {
                private Network current = initial;

                @Override public void onAvailable(Network network) {
                    if (callback != this || network.equals(current)) return;
                    current = network;
                    reconnect.run();
                }
                @Override public void onLost(Network network) {
                    if (callback == this && network.equals(current)) current = null;
                }
            };
            service.registerDefaultNetworkCallback(callback, main);
            manager = service;
        } catch (RuntimeException unavailable) { callback = null; /* Timed retries still work. */ }
    }

    void stop() {
        ConnectivityManager.NetworkCallback previous = callback;
        callback = null;
        if (previous == null) return;
        try { manager.unregisterNetworkCallback(previous); }
        catch (RuntimeException ignored) { /* Already unregistered. */ }
        manager = null;
    }
}
