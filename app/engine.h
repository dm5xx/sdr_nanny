// The Go program behind the window. It runs as a hidden child process; see app.go for the protocol.
#pragma once
#include <QJsonObject>
#include <QProcess>
#include <QTimer>

class Engine : public QObject {
    Q_OBJECT
public:
    explicit Engine(QStringList args, QObject *parent = nullptr);
    ~Engine() override;

    void start(); // the mode comes first: a stray word would end the option parsing of the engine
    void stop(); // the radios go to receive first; stopped() follows
    bool running() const { return process.state() != QProcess::NotRunning; }
    bool stopAndWait();

    void setGain(const QString &name, double db);
    void setAutoGain(const QString &name);
    void setDrive(const QString &name, int percent);
    void setAudio(const QString &name, int db);
    void unlock(const QString &name); // allow transmitting again after too high a SWR
    void setLevel(const QString &name, bool on); // measure the right audio level, see flex/level.go

    // One-shot calls of the same program. An empty object and *error on failure.
    QJsonObject describe(QString *error) const;
    QString save(const QJsonObject &changes) const; // the error, or empty
    QJsonObject updateStep(const QString &step, int limit) const; // -update-run=...; waits, so only "install" from the window's thread
    QString path() const { return program; }
    void directory(bool fresh); // the receivers on the internet; directoryRead() follows

signals:
    void state(const QJsonObject &info, const QJsonArray &slices);
    void directoryRead(const QJsonObject &answer); // Parts or Error, see printDirectory in devices.go
    void logLine(const QString &line);
    void stopped(const QString &error); // empty if it was asked to and ended cleanly

private:
    QByteArray call(const QString &option, const QByteArray &input, QString *error, int limit = 10000) const;
    void send(const QJsonObject &command);
    void readState();
    void readLog();
    void finished();

    QString program;
    QStringList args;
    QProcess process, lookup;
    QTimer impatience, lookupLimit;
    QByteArray logRest;
    QString error;
    bool asked = false;
};
