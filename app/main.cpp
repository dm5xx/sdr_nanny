// SDR-Nanny, the window. Licence: GPL-3.0-or-later. All arguments go to the engine, e.g. -sim.
#include <QApplication>
#include <QFileInfo>
#include <QIcon>
#include <QLocalServer>
#include <QLocalSocket>
#include <QMessageBox>
#include <QProcess>
#include <QStyleFactory>

#include "mainwindow.h"
#include "theme.h"

int main(int argc, char **argv) {
    QApplication app(argc, argv);
    QApplication::setStyle(QStyleFactory::create("Fusion"));
    Theme::apply();

    if (argc > 1 && !qstrcmp(argv[1], "-selftest")) // an update is tried before it is installed: all DLLs and plugins are there
        return 0;

    const auto self = QApplication::applicationFilePath(); // an update renames the running file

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
    const int code = app.exec();
    if (w.startAgain()) { // after an update: the new program takes over
        server.close();
        if (!QProcess::startDetached(self, app.arguments().mid(1), QFileInfo(self).path()))
            QMessageBox::warning(nullptr, "SDR-Nanny", QObject::tr("Das Update ist eingespielt, aber SDR-Nanny lässt sich nicht von selbst neu starten. Bitte selbst starten."));
    }
    return code;
}
