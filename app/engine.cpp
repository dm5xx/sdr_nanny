#include "engine.h"

#include <QCoreApplication>
#include <utility>
#include <QJsonArray>
#include <QJsonDocument>

static constexpr int stopLimit = 12000; // ms; the program itself gives the radios 8.5 s
static constexpr int lookupTime = 60000; // ms; it gives the internet 40 s

Engine::Engine(QStringList a, QObject *parent) : QObject(parent), args(std::move(a)) {
    program = qEnvironmentVariable("SDR_NANNY_ENGINE", QCoreApplication::applicationDirPath() + "/sdr-nanny-engine.exe");
    connect(&process, &QProcess::readyReadStandardOutput, this, &Engine::readState);
    connect(&process, &QProcess::readyReadStandardError, this, &Engine::readLog);
    connect(&process, &QProcess::finished, this, &Engine::finished);
    connect(&process, &QProcess::errorOccurred, this, [this](QProcess::ProcessError e) {
        if (e == QProcess::FailedToStart) {
            error = tr("%1 lässt sich nicht starten: %2").arg(program, process.errorString());
            finished();
        }
    });
    connect(&lookup, &QProcess::finished, this, [this] {
        lookupLimit.stop();
        auto o = QJsonDocument::fromJson(lookup.readAllStandardOutput()).object();
        if (o.isEmpty())
            o["Error"] = tr("Die Listen lassen sich nicht laden.");
        emit directoryRead(o);
    });
    connect(&lookup, &QProcess::errorOccurred, this, [this](QProcess::ProcessError e) {
        if (e == QProcess::FailedToStart)
            emit directoryRead({{"Error", tr("%1 lässt sich nicht starten: %2").arg(program, lookup.errorString())}});
    });
    connect(&keeper, &QProcess::finished, this, [this] { kept(true); });
    connect(&keeper, &QProcess::errorOccurred, this, [this](QProcess::ProcessError e) {
        if (e == QProcess::FailedToStart)
            kept(false);
    });
    keeperLimit.setSingleShot(true);
    keeperLimit.setInterval(10000);
    connect(&keeperLimit, &QTimer::timeout, &keeper, &QProcess::kill);
    lookupLimit.setSingleShot(true);
    lookupLimit.setInterval(lookupTime);
    connect(&lookupLimit, &QTimer::timeout, &lookup, &QProcess::kill);
    impatience.setSingleShot(true);
    impatience.setInterval(stopLimit);
    connect(&impatience, &QTimer::timeout, this, [this] {
        emit logLine(tr("Das Funkprogramm endet nicht und wird abgebrochen. Bitte an den Geräten nachsehen, ob sie auf Empfang sind."));
        process.kill();
    });
}

Engine::~Engine() {
    blockSignals(true);
    settle();
    keeper.disconnect(this);
    process.disconnect(this);
    lookup.disconnect(this);
    lookup.kill(); // reads only; its cache file is replaced in one step
    lookup.waitForFinished(2000);
    if (running()) {
        stop();
        if (!process.waitForFinished(stopLimit))
            process.kill();
    }
}

void Engine::start() {
    error.clear();
    logRest.clear();
    asked = false;
    process.start(program, QStringList{"-app"} + args);
}

void Engine::send(const QJsonObject &command) {
    if (running())
        process.write(QJsonDocument(command).toJson(QJsonDocument::Compact) + '\n');
}

void Engine::stop() {
    if (!running() || asked)
        return;
    asked = true;
    send({{"Quit", true}});
    process.closeWriteChannel();
    impatience.start();
}

bool Engine::stopAndWait() {
    stop();
    return !running() || process.waitForFinished(stopLimit);
}

void Engine::setGain(const QString &name, double db) { send({{"Gain", QJsonObject{{"Name", name}, {"Gain", db}}}}); }
void Engine::setAutoGain(const QString &name) { send({{"Gain", QJsonObject{{"Name", name}, {"Gain", QJsonValue::Null}}}}); }

void Engine::setDrive(const QString &name, int percent) { send({{"Drive", QJsonObject{{"Name", name}, {"Drive", percent}}}}); }

void Engine::setAudio(const QString &name, double db) { send({{"Audio", QJsonObject{{"Name", name}, {"Audio", db}}}}); }

void Engine::unlock(const QString &name) { send({{"Unlock", name}}); }

void Engine::setLevel(const QString &name, bool on) { send({{"Level", QJsonObject{{"Name", name}, {"On", on}}}}); }

void Engine::readState() {
    while (process.canReadLine()) {
        const auto o = QJsonDocument::fromJson(process.readLine()).object();
        if (o.contains("Error"))
            error = o["Error"].toString();
        if (o.contains("Info"))
            emit state(o["Info"].toObject(), o["Slices"].toArray());
    }
}

void Engine::readLog() {
    logRest += process.readAllStandardError();
    for (qsizetype n; (n = logRest.indexOf('\n')) >= 0; logRest.remove(0, n + 1))
        emit logLine(QString::fromUtf8(logRest.first(n)).trimmed());
}

void Engine::finished() {
    impatience.stop();
    readState();
    readLog();
    if (error.isEmpty() && (!asked || process.exitStatus() == QProcess::CrashExit || process.exitCode() != 0))
        error = tr("Das Funkprogramm ist nicht ordentlich beendet worden (Code %1). Bitte an den Geräten nachsehen, ob sie auf Empfang sind. "
                   "Das Protokoll zeigt die letzten Meldungen.").arg(process.exitCode());
    emit stopped(error);
}

void Engine::directory(bool fresh) {
    if (lookup.state() != QProcess::NotRunning)
        return;
    lookup.start(program, QStringList{fresh ? "-directory=new" : "-directory=cached"} + args);
    lookup.closeWriteChannel();
    lookupLimit.start();
}

QByteArray Engine::call(const QString &option, const QByteArray &input, QString *error, int limit) const {
    QProcess p;
    p.start(program, QStringList{option} + args);
    p.write(input);
    p.closeWriteChannel();
    if (!p.waitForFinished(limit) || p.exitCode() != 0) {
        *error = tr("%1 antwortet nicht: %2 %3").arg(program, p.errorString(), QString::fromUtf8(p.readAllStandardError()).trimmed());
        return {};
    }
    return p.readAllStandardOutput();
}

QJsonObject Engine::describe(QString *error) const {
    const auto o = QJsonDocument::fromJson(call("-describe", {}, error)).object();
    if (!o["Error"].toString().isEmpty())
        *error = o["Error"].toString();
    return o;
}

QJsonObject Engine::updateStep(const QString &step, int limit) const {
    QString error;
    auto o = QJsonDocument::fromJson(call("-update-run=" + step, {}, &error, limit)).object();
    if (!error.isEmpty())
        o["Error"] = error;
    return o;
}

QString Engine::saveError(const QByteArray &answer) {
    const auto o = QJsonDocument::fromJson(answer).object();
    return o.contains("Error") ? o["Error"].toString() : tr("Unverständliche Antwort beim Speichern.");
}

QString Engine::save(const QJsonObject &changes) {
    settle(); // never two at the same file
    QString error;
    const auto answer = call("-save", QJsonDocument(changes).toJson(), &error);
    return error.isEmpty() ? saveError(answer) : error;
}

void Engine::saveLater(const QJsonObject &changes) {
    for (auto i = changes.begin(); i != changes.end(); ++i)
        waiting[i.key()] = i.value(); // the latest wins
    if (keeping.isEmpty())
        keep();
}

void Engine::keep() {
    keeping = std::exchange(waiting, {});
    keeperLimit.start();
    keeper.start(program, QStringList{"-save"} + args);
    keeper.write(QJsonDocument(keeping).toJson());
    keeper.closeWriteChannel();
}

void Engine::kept(bool started) {
    keeperLimit.stop();
    const auto done = std::exchange(keeping, {});
    const auto error = !started || keeper.exitStatus() != QProcess::NormalExit || keeper.exitCode() != 0
        ? tr("%1 antwortet nicht: %2").arg(program, keeper.errorString()) : saveError(keeper.readAllStandardOutput());
    emit saved(done, error);
    if (!waiting.isEmpty() && keeping.isEmpty())
        QTimer::singleShot(0, this, [this] { // not from inside a signal of the same process
            if (!waiting.isEmpty() && keeping.isEmpty())
                keep();
        });
}

void Engine::settle() {
    while (!keeping.isEmpty() || !waiting.isEmpty()) {
        if (keeping.isEmpty())
            keep();
        if (!keeping.isEmpty() && !keeper.waitForFinished(10000) && !keeping.isEmpty()) {
            keeper.kill();
            if (!keeper.waitForFinished(2000) && !keeping.isEmpty())
                kept(false);
        }
    }
}
