// Looks for a newer SDR-Nanny now and then and says when it is ready to be installed. The work is done by the engine
// (update/update.go); installing itself happens in MainWindow, once the engine has left every radio on receive.
#pragma once
#include <QJsonObject>
#include <QProcess>
#include <QTimer>

class Updater : public QObject {
    Q_OBJECT
public:
    explicit Updater(const QString &engine, QObject *parent = nullptr);
    ~Updater() override;
    void setMode(const QString &mode); // auto, melden, aus
    void look();                       // now
    void fetch();                      // the user wants the release that was only reported
    bool automatic() const { return mode == "auto"; }
    QString version() const { return found["Version"].toString(); }
    QString notes() const { return found["Notes"].toString(); }
    bool ready() const { return found["Ready"].toBool(); } // unpacked, may be installed
    void failed();                                         // it could not be installed: not again before the next start
    bool given() const { return gaveUp; }

    // AetherSDR's own installation on this computer; SDR_NANNY_AETHER replaces it (tests).
    static QString aetherVersion();

signals:
    void changed();
    void problem(const QString &text);

private:
    void run(const QString &step);
    void notStarted(QProcess::ProcessError);
    QString engine, mode = "aus";
    QProcess process;
    QTimer timer;
    QJsonObject found;
    bool gaveUp = false;
};
