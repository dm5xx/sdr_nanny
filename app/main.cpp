// SDR-Nanny, the window. Licence: GPL-3.0-or-later. All arguments go to the engine, e.g. -sim.
#include <QApplication>
#include <QIcon>
#include <QLocalServer>
#include <QLocalSocket>
#include <QStyleFactory>

#include "mainwindow.h"
#include "theme.h"

int main(int argc, char **argv) {
    QApplication app(argc, argv);
    QApplication::setStyle(QStyleFactory::create("Fusion"));
    Theme::apply();

    // One window per user: a second start only shows the first one.
    const QString one = "sdr-nanny-" + qEnvironmentVariable("USERNAME");
    QLocalSocket first;
    first.connectToServer(one);
    if (first.waitForConnected(300))
        return 0;
    QLocalServer server;
    server.setSocketOptions(QLocalServer::UserAccessOption);
    server.listen(one);

    MainWindow w(app.arguments().mid(1));
    QObject::connect(&server, &QLocalServer::newConnection, &w, [&] {
        server.nextPendingConnection()->deleteLater();
        w.raiseWindow();
    });
    w.show();
    return app.exec();
}
